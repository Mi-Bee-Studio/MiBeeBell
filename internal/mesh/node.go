// Package mesh implements the all-active HA cluster (ADR-029, docs/mesh.md):
// memberlist gossip membership, dead-man's-switch events (bell.node_down /
// bell.node_up), the cross-node claim lease protocol (notification
// uniqueness with takeover on lease expiry) and silence synchronization.
// Every node is self-sufficient; the mesh only prevents duplicate sends.
package mesh

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/memberlist"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Config assembles a mesh node.
type Config struct {
	BindAddr   string // bind address (default 0.0.0.0; tests use 127.0.0.1)
	NodeName   string
	BindPort   int // 0 = random free port
	Peers      []string
	Bus        Publisher // node lifecycle events land on the bus
	DB         *store.DB // silence sync persistence
	Logger     *slog.Logger
	Clock      func() time.Time
	DeathDelay time.Duration // grace before node_down (default 30s)
	ClaimLease time.Duration // claim lease TTL (default 90s)
}

// Publisher is satisfied by *eventbus.Bus.
type Publisher interface {
	Publish(*bellapi.Event)
}

// Node is one mesh member.
type Node struct {
	cfg    Config
	logger *slog.Logger
	// list is written by Start and read from memberlist callback goroutines
	// (NotifyMsg → sendSnapshotTo/broadcast) that go live inside
	// memberlist.Create — an atomic keeps that window race-free.
	list  atomic.Pointer[memberlist.Memberlist]
	clock func() time.Time

	mu       sync.Mutex
	claims   map[string]claim // dedup key → lease
	deadSeen map[string]bool  // peers we already emitted node_down for
	deaths   map[string]*time.Timer
}

type claim struct {
	holder string
	until  time.Time
}

// wire messages exchanged via memberlist direct sends (Delegate.NotifyMsg)
type msg struct {
	T        string          `json:"t"` // claim | silence-upsert | silence-delete | silences-request | silences-snapshot
	Key      string          `json:"key,omitempty"`
	Node     string          `json:"node,omitempty"`
	Until    int64           `json:"until,omitempty"` // unix ms
	Silence  *store.Silence  `json:"silence,omitempty"`
	Silences []store.Silence `json:"silences,omitempty"`
}

// New builds (but does not start) a mesh node.
func New(cfg Config) *Node {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	clock := cfg.Clock
	if clock == nil {
		clock = time.Now
	}
	if cfg.DeathDelay <= 0 {
		cfg.DeathDelay = 30 * time.Second
	}
	if cfg.ClaimLease <= 0 {
		cfg.ClaimLease = 90 * time.Second
	}
	return &Node{
		cfg: cfg, logger: logger, clock: clock,
		claims: map[string]claim{}, deadSeen: map[string]bool{}, deaths: map[string]*time.Timer{},
	}
}

// delegate implements memberlist Delegate (custom messages) and
// EventDelegate (join/leave). Callbacks run on memberlist's internal
// goroutines while it may hold its router lock — anything that calls back
// into the Memberlist (Members/SendBestEffort) MUST be dispatched async
// or it deadlocks.
type delegate struct{ n *Node }

func (d *delegate) NodeMeta(int) []byte { return nil }

// NotifyMsg receives direct messages (claims, silence ops, snapshots).
func (d *delegate) NotifyMsg(b []byte) {
	var m msg
	if err := json.Unmarshal(b, &m); err != nil {
		d.n.logger.Warn("mesh: bad message", "err", err)
		return
	}
	switch m.T {
	case "claim":
		d.n.applyClaim(m.Key, m.Node, time.UnixMilli(m.Until))
	case "silence-upsert":
		if m.Silence != nil && d.n.cfg.DB != nil {
			s := *m.Silence
			s.ID = 0 // let local DB assign
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			d.n.upsertSilence(ctx, s)
		}
	case "silence-delete":
		if m.Key != "" && d.n.cfg.DB != nil {
			// rows carry per-node IDs, so deletion matches by content key
			go d.n.deleteSilencesByKey(m.Key)
		}
	case "silences-request":
		// async: sendSnapshotTo touches list.Members/SendBestEffort
		go d.n.sendSnapshotTo(m.Node)
	case "silences-snapshot":
		if d.n.cfg.DB != nil {
			go d.n.applySnapshot(m.Silences)
		}
	}
}

func (d *delegate) GetBroadcasts(int, int) [][]byte { return nil }
func (d *delegate) LocalState(bool) []byte          { return nil }
func (d *delegate) MergeRemoteState([]byte, bool)   {}

// eventDelegate tracks membership changes.
type eventDelegate struct{ n *Node }

func (e *eventDelegate) NotifyJoin(node *memberlist.Node) {
	// gossip can echo our own membership back to us (learned via a peer);
	// self-events are noise and MUST be dropped or a peer's stale view of
	// us would trigger node_down/up for ourselves
	if node.Name == e.n.cfg.NodeName {
		return
	}
	e.n.logger.Info("mesh: peer joined", "peer", node.Name, "addr", node.Addr.String())
	e.n.mu.Lock()
	if t, ok := e.n.deaths[node.Name]; ok {
		t.Stop()
		delete(e.n.deaths, node.Name)
	}
	wasDown := e.n.deadSeen[node.Name]
	if wasDown {
		e.n.deadSeen[node.Name] = false
	}
	e.n.mu.Unlock()
	if wasDown {
		e.n.publish("bell.node_up", bellapi.SeverityInfo, node.Name, fmt.Sprintf("mesh 节点 %s 已恢复", node.Name))
	}
}

// NotifyLeave fires when SWIM confirms a peer gone. We wait DeathDelay for a
// rejoin before declaring it down (partition false-alarm guard, mesh.md §3).
func (e *eventDelegate) NotifyLeave(node *memberlist.Node) {
	if node.Name == e.n.cfg.NodeName {
		return // self echo via a peer's stale view
	}
	name := node.Name
	e.n.logger.Warn("mesh: peer lost, scheduling dead-man check", "peer", name, "grace", e.n.cfg.DeathDelay)
	e.n.mu.Lock()
	if _, pending := e.n.deaths[name]; pending {
		e.n.mu.Unlock()
		return
	}
	timer := time.AfterFunc(e.n.cfg.DeathDelay, func() {
		e.n.mu.Lock()
		delete(e.n.deaths, name)
		already := e.n.deadSeen[name]
		e.n.deadSeen[name] = true
		e.n.mu.Unlock()
		if already {
			return
		}
		e.n.logger.Error("mesh: node down", "peer", name)
		e.n.publish("bell.node_down", bellapi.SeverityCritical, name, fmt.Sprintf("mesh 节点 %s 失联（已过宽限期）", name))
	})
	e.n.deaths[name] = timer
	e.n.mu.Unlock()
}

func (e *eventDelegate) NotifyUpdate(*memberlist.Node) {}

// Start creates the memberlist and joins the peers.
func (n *Node) Start() error {
	mc := memberlist.DefaultLANConfig()
	mc.Name = n.cfg.NodeName
	if n.cfg.BindAddr != "" {
		mc.BindAddr = n.cfg.BindAddr
	}
	bindPort := n.cfg.BindPort
	if bindPort == 0 {
		// memberlist's own dynamic bind can land in OS-excluded port ranges
		// (notably Windows/Hyper-V) — probe a dual-protocol port ourselves
		// and pin it; 0 means "nothing found, gamble with dynamic"
		bindPort, _ = probeFreeUDPPort(mc.BindAddr)
	}
	mc.BindPort = bindPort
	mc.AdvertisePort = bindPort
	mc.Events = &eventDelegate{n}
	mc.Delegate = &delegate{n}
	mc.Logger = log.New(io.Discard, "", 0) // silence memberlist chatter; we log via slog
	list, err := memberlist.Create(mc)
	if err != nil {
		// memberlist binds BOTH udp+tcp on the port and OS exclusion ranges
		// differ per protocol — re-probe and retry a few times
		for range 3 {
			p, perr := probeFreeUDPPort(mc.BindAddr)
			if perr != nil {
				break
			}
			mc.BindPort = p
			mc.AdvertisePort = p
			list, err = memberlist.Create(mc)
			if err == nil {
				break
			}
		}
		if err != nil {
			return fmt.Errorf("mesh create: %w", err)
		}
	}
	n.list.Store(list)
	if len(n.cfg.Peers) > 0 {
		if joined, err := list.Join(n.cfg.Peers); err != nil {
			n.logger.Warn("mesh: initial join failed, will keep retrying via gossip", "err", err)
		} else {
			n.logger.Info("mesh: joined", "peers", joined)
			// the joiner asks the cluster for its silences (snapshot sync);
			// by now the member list has at least the joined peer
			self := n.cfg.NodeName
			go n.broadcast(msg{T: "silences-request", Node: self})
		}
	}
	return nil
}

// probeFreeUDPPort finds a port that can hold BOTH a UDP and a TCP socket
// (memberlist binds both on one port; OS exclusion ranges differ per
// protocol, notably on Windows). Holding the TCP socket while probing UDP
// removes the close/rebind race. Returns 0 when nothing was found — callers
// then fall back to memberlist's own dynamic bind.
func probeFreeUDPPort(addr string) (int, error) {
	if addr == "" {
		addr = "0.0.0.0"
	}
	for range 10 {
		// brief startup probe; a context wrapper is pure ceremony here
		l, err := new(net.ListenConfig).Listen(context.Background(), "tcp", addr+":0") // #nosec G102 -- ephemeral probe, not an exposed endpoint
		if err != nil {
			return 0, err
		}
		port := l.Addr().(*net.TCPAddr).Port
		// UDP on the same port while TCP is held
		c, uerr := new(net.ListenConfig).ListenPacket(context.Background(), "udp", net.JoinHostPort(addr, fmt.Sprintf("%d", port)))
		if uerr == nil {
			_ = c.Close()
			_ = l.Close()
			return port, nil
		}
		_ = l.Close() // UDP-excluded: next TCP port
	}
	return 0, nil
}

// Stop leaves the cluster cleanly.
func (n *Node) Stop() {
	if l := n.list.Load(); l != nil {
		_ = l.Shutdown()
	}
	n.mu.Lock()
	for _, t := range n.deaths {
		t.Stop()
	}
	n.deaths = map[string]*time.Timer{}
	n.mu.Unlock()
}

// Members lists live peer names (including self).
func (n *Node) Members() []string {
	l := n.list.Load()
	if l == nil {
		return []string{n.cfg.NodeName}
	}
	var out []string
	for _, m := range l.Members() {
		out = append(out, m.Name)
	}
	sort.Strings(out)
	return out
}

// ── claim protocol (mesh.md §2) ─────────────────────────────────────────

// pruneClaimsLocked drops expired leases so the claims map never grows
// without bound (caller holds n.mu).
func (n *Node) pruneClaimsLocked(now time.Time) {
	for k, c := range n.claims {
		if !now.Before(c.until) {
			delete(n.claims, k)
		}
	}
}

// CanDeliver reports whether this node may deliver for the dedup key:
// true when we hold the lease, it is free, or it expired (takeover).
// Read-only probe; delivery paths should use the atomic TryClaim.
func (n *Node) CanDeliver(key string) bool {
	now := n.clock()
	n.mu.Lock()
	defer n.mu.Unlock()
	n.pruneClaimsLocked(now)
	c, ok := n.claims[key]
	if !ok || c.holder == n.cfg.NodeName || !now.Before(c.until) {
		return true
	}
	return false
}

// TryClaim atomically checks whether this node may deliver for key and, if
// so, takes the lease (and broadcasts it) in one locked step — closing the
// check-then-claim window where two nodes/workers could both send (#115).
func (n *Node) TryClaim(key string) bool {
	if key == "" {
		return true
	}
	now := n.clock()
	n.mu.Lock()
	n.pruneClaimsLocked(now)
	if c, ok := n.claims[key]; ok && c.holder != n.cfg.NodeName {
		n.mu.Unlock()
		return false
	}
	until := now.Add(n.cfg.ClaimLease)
	n.claims[key] = claim{holder: n.cfg.NodeName, until: until}
	n.mu.Unlock()
	n.broadcast(msg{T: "claim", Key: key, Node: n.cfg.NodeName, Until: until.UnixMilli()})
	return true
}

// Claim takes the lease for a key and tells the peers (unconditional; kept
// for callers/tests that explicitly renew).
func (n *Node) Claim(key string) {
	if key == "" {
		return
	}
	until := n.clock().Add(n.cfg.ClaimLease)
	n.applyClaim(key, n.cfg.NodeName, until)
	n.broadcast(msg{T: "claim", Key: key, Node: n.cfg.NodeName, Until: until.UnixMilli()})
}

// HolderOf exposes the current holder (audit/UI; empty when free).
func (n *Node) HolderOf(key string) string {
	now := n.clock()
	n.mu.Lock()
	defer n.mu.Unlock()
	n.pruneClaimsLocked(now)
	c, ok := n.claims[key]
	if !ok || !now.Before(c.until) {
		return ""
	}
	return c.holder
}

// Status is the /api/v1/mesh snapshot (observability, mesh.md §6).
type Status struct {
	Node    string   `json:"node"`
	Members []string `json:"members"`
	Claims  int      `json:"active_claims"`
}

// Status reports this node's view of the cluster.
func (n *Node) Status() Status {
	now := n.clock()
	n.mu.Lock()
	n.pruneClaimsLocked(now)
	live := len(n.claims)
	n.mu.Unlock()
	return Status{Node: n.cfg.NodeName, Members: n.Members(), Claims: live}
}

func (n *Node) applyClaim(key, holder string, until time.Time) {
	if key == "" {
		return
	}
	n.mu.Lock()
	n.pruneClaimsLocked(n.clock())
	// a later expiry always wins; equal expiry keeps first writer
	if c, ok := n.claims[key]; ok && c.until.After(until) {
		n.mu.Unlock()
		return
	}
	n.claims[key] = claim{holder: holder, until: until}
	n.mu.Unlock()
}

// upsertSilence inserts a synced silence unless an identical one (same
// content key) already exists locally — mesh retries/resends must not
// multiply rows.
func (n *Node) upsertSilence(ctx context.Context, s store.Silence) {
	key := silenceKey(s)
	list, err := n.cfg.DB.ListSilences(ctx)
	if err != nil {
		n.logger.Warn("mesh: silence upsert lookup failed", "err", err)
		return
	}
	for _, cur := range list {
		if silenceKey(cur) == key {
			return // already present
		}
	}
	if err := n.cfg.DB.InsertSilence(ctx, &s); err != nil {
		n.logger.Warn("mesh: silence upsert failed", "err", err)
	}
}

// ── messaging ───────────────────────────────────────────────────────────

func (n *Node) broadcast(m msg) {
	l := n.list.Load()
	if l == nil {
		return
	}
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	for _, peer := range l.Members() {
		if peer.Name == n.cfg.NodeName {
			continue
		}
		if err := l.SendBestEffort(peer, b); err != nil {
			n.logger.Warn("mesh: send failed", "peer", peer.Name, "err", err)
		}
	}
}

func (n *Node) sendSnapshotTo(nodeName string) {
	l := n.list.Load()
	if l == nil || n.cfg.DB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	silences, err := n.cfg.DB.ListSilences(ctx)
	if err != nil {
		return
	}
	for i := range silences {
		silences[i].ID = 0 // receiver assigns its own
	}
	b, err := json.Marshal(msg{T: "silences-snapshot", Silences: silences})
	if err != nil {
		return
	}
	// the requester's join may not have reached our member table yet when
	// its request arrives (UDP racing the TCP push/pull) — poll briefly
	for i := 0; i < 10; i++ {
		for _, peer := range l.Members() {
			if peer.Name == nodeName {
				if err := l.SendReliable(peer, b); err != nil {
					n.logger.Warn("mesh: snapshot send failed", "peer", nodeName, "err", err)
				}
				return
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	n.logger.Warn("mesh: snapshot target not in member list", "peer", nodeName)
}

// BroadcastSilenceUpsert propagates an API silence change to the peers.
func (n *Node) BroadcastSilenceUpsert(s store.Silence) {
	s.ID = 0
	n.broadcast(msg{T: "silence-upsert", Silence: &s})
}

// BroadcastSilenceDelete propagates an API silence deletion. Silences are
// matched by content across nodes (IDs are per-node).
func (n *Node) BroadcastSilenceDelete(s store.Silence) {
	n.broadcast(msg{T: "silence-delete", Key: silenceKey(s)})
}

func (n *Node) deleteSilencesByKey(key string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	list, err := n.cfg.DB.ListSilences(ctx)
	if err != nil {
		return
	}
	for _, s := range list {
		if silenceKey(s) == key {
			if err := n.cfg.DB.DeleteSilence(ctx, s.ID); err != nil {
				n.logger.Warn("mesh: silence delete failed", "id", s.ID, "err", err)
			}
		}
	}
}

func (n *Node) publish(eventType, severity, peer, body string) {
	if n.cfg.Bus == nil {
		return
	}
	now := n.clock()
	ev := &bellapi.Event{
		ID:        bellapi.NewEventID(),
		Source:    "mibee-bell-mesh",
		SourceRef: peer,
		Type:      eventType,
		Severity:  severity,
		Title:     eventType + ": " + peer,
		Body:      body,
		Tags:      map[string]string{"peer": peer},
		DedupKey:  bellapi.AutoDedupKey("mibee-bell-mesh", eventType, peer),
		Node:      n.cfg.NodeName,
		FiredAt:   now,
		CreatedAt: now,
	}
	n.cfg.Bus.Publish(ev)
}

func silenceKey(s store.Silence) string {
	b, _ := json.Marshal([]any{s.Match, s.StartsAt.UnixMilli(), s.EndsAt.UnixMilli(), s.CronExpr})
	return string(b)
}

// applySnapshot merges an incoming silences snapshot into the local DB
// (dedup by content key; IDs are per-node).
func (n *Node) applySnapshot(in []store.Silence) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	local, err := n.cfg.DB.ListSilences(ctx)
	if err != nil {
		return
	}
	have := map[string]bool{}
	for _, s := range local {
		have[silenceKey(s)] = true
	}
	added := 0
	for i := range in {
		s := in[i]
		key := silenceKey(s)
		if have[key] {
			continue
		}
		have[key] = true // the incoming batch may carry duplicates itself
		s.ID = 0
		if err := n.cfg.DB.InsertSilence(ctx, &s); err == nil {
			added++
		}
	}
	n.logger.Info("mesh: silences snapshot applied", "received", len(in), "added", added)
}
