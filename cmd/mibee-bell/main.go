// Command mibee-bell is the MiBee ecosystem alert notification hub.
//
// Pipeline (docs/architecture.md §2):
//
//	ingest (MQTT / webhook / Alertmanager / Bark-compat)
//	  → normalize Event → route rules → dedup / cooldown / escalation / silence
//	  → channel dispatch (wecom / dingtalk / feishu / smtp / telegram / ... + scout)
package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	// Embed the IANA tz database: Windows and minimal containers have no
	// /usr/share/zoneinfo, so the default render.timezone (Asia/Shanghai)
	// would fail validation and the binary would not start at all.
	_ "time/tzdata"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ai"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ai/embedded"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/api"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/auth"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channel"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/channelcheck"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/clawpoll"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/config"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/desktop"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/digest"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/discovery"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/dispatch"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/eventbus"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/federation"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/heartbeat"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/email"
	beat "github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/heartbeat"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/hook"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/mqtt"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/ingest/webhook"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/mesh"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/metrics"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/pipeline"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/render"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/rule"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/secret"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/seed"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/subscription"
	"github.com/Mi-Bee-Studio/MiBeeBell/internal/telemetry"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
	"github.com/Mi-Bee-Studio/MiBeeBell/web"
)

var version = "dev"

// listenTCP pins the socket family to the configured address: a literal IPv4
// host (notably the fnOS default 0.0.0.0) must stay AF_INET instead of Go's
// implicit dual-stack [::] wildcard (fnOS store review: public IPv6 exposure).
func listenTCP(addr string) (net.Listener, error) {
	return new(net.ListenConfig).Listen(context.Background(), config.ListenNetwork(addr), addr)
}

// aiRunnerConfig builds the pipeline AI config plus the operational
// self-alert hooks. Both initial wiring and hot settings reload use this
// function so a reloaded analyzer can never silently lose its breaker
// notification hook.
func aiRunnerConfig(cfg config.Config, analyzers []bellapi.Analyzer, bus *eventbus.Bus, node string) pipeline.AIConfig {
	budget := cfg.AI.DailyBudget
	return pipeline.AIConfig{
		Analyzers: analyzers, DailyBudget: budget,
		CacheTTL:         time.Duration(cfg.AI.CacheTTLSeconds) * time.Second,
		BreakerThreshold: cfg.AI.BreakerFailureThreshold,
		BreakerCooldown:  time.Duration(cfg.AI.BreakerCooldownSeconds) * time.Second,
		OnBudgetExhausted: func(at time.Time) {
			// research §6.5 mechanism 5: trip notification flows through the
			// same pipeline as any source (deduped per day)
			bus.Publish(&bellapi.Event{
				Source: "mibee-bell", Type: "ai.budget_exhausted", Severity: bellapi.SeverityWarning,
				Title: "AI 日预算已熔断", Body: fmt.Sprintf("今日 %d 次云分析（tier-2）预算耗尽，已停用云分析；本地 tier-1 模型不受影响。", budget),
				DedupKey: "ai-budget-" + at.UTC().Format("2006-01-02"), Node: node,
				FiredAt: at, CreatedAt: time.Now(),
			})
		},
		OnAnalyzerDegraded: func(name, reason string) {
			// ADR-032 self-alert: the AI layer ringing its own bell — an
			// analyzer whose breaker opened is an operational incident,
			// discoverable like any other alert (needs a matching rule
			// to notify, see docs/observability.md §runbook).
			bus.Publish(&bellapi.Event{
				Source: "mibee-bell", Type: "ai.analyzer_degraded", Severity: bellapi.SeverityError,
				Title: "AI 分析器熔断", Body: fmt.Sprintf("分析器 %s 连续失败已熔断（原因 %s）；告警管道不受影响，该分析器进入冷却后自动试探恢复。", name, reason),
				DedupKey: "ai-degraded-" + name, Node: node,
				FiredAt: time.Now(), CreatedAt: time.Now(),
			})
		},
	}
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "hash-password":
			return runHashPassword(args[1:])
		case "encrypt-config":
			return runEncryptConfig(args[1:])
		case "service":
			return runService(args[1:])
		case "notify":
			return runNotify(args[1:])
		case "import":
			return runImport(args[1:])
		case "check-config":
			return runCheckConfig(args[1:])
		case "mcp":
			return runMCP(args[1:])
		}
	}
	return runServe(args)
}

// runService implements `mibee-bell service <action>` (Windows SCM wrapper,
// issue #63). `run` is the SCM-only entry — refused for interactive use.
func runService(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: mibee-bell service install|uninstall|start|stop|run [--config path]")
		return 2
	}
	switch args[0] {
	case "run":
		if !desktop.IsServiceMode() {
			fmt.Fprintln(os.Stderr, "service run: only the Windows Service Control Manager may invoke this")
			return 1
		}
		return desktop.RunUnderSCM(runServe)
	case "install", "uninstall", "start", "stop":
		return desktop.ServiceCommand(args[0], args[1:])
	default:
		fmt.Fprintf(os.Stderr, "unknown service action %q (want install|uninstall|start|stop)\n", args[0])
		return 2
	}
}

// runServe loads the config and runs the server until the context is
// cancelled (Ctrl+C / SIGTERM / SCM stop / tray Quit).
func runServe(args []string) int {

	fs := flag.NewFlagSet("mibee-bell", flag.ExitOnError)
	configPath := fs.String("config", "config.yaml", "config file path (missing file = zero-config defaults)")
	listen := fs.String("listen", "", "override server.listen")
	showVersion := fs.Bool("version", false, "print version and exit")
	noTray := fs.Bool("no-tray", false, "disable the desktop tray icon (Windows/Linux desktop sessions)")
	_ = fs.Parse(args)

	if *showVersion {
		fmt.Println("mibee-bell", version)
		return 0
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(logger)

	cfg, err := config.Load(*configPath)
	if err != nil {
		logger.Error("config", "err", err)
		return 1
	}

	// OTel traces (ADR-033): OTLP export + W3C propagation on every HTTP
	// surface. Observability must never take availability hostage — a bad
	// endpoint or an unreachable collector degrades to "no traces", never
	// a refuse-to-start.
	var otelShutdown telemetry.ShutdownFunc
	otelShutdown, terr := telemetry.Setup(context.Background(), telemetry.Options{
		Enabled: cfg.Otel.Enabled, Endpoint: cfg.Otel.Endpoint, Protocol: cfg.Otel.Protocol,
		Insecure: cfg.Otel.Insecure, Headers: cfg.Otel.Headers, SampleRatio: cfg.Otel.SampleRatio,
		ServiceName: cfg.Otel.ServiceName, ServiceVer: version,
	})
	if terr != nil {
		logger.Warn("otel disabled (setup failed; continuing without traces)", "err", terr)
	} else if cfg.Otel.Enabled {
		logger.Info("otel tracing enabled", "endpoint", cfg.Otel.Endpoint,
			"protocol", cfg.Otel.Protocol, "sample_ratio", cfg.Otel.SampleRatio)
	}
	// every log line inside a span carries trace_id/span_id (ADR-033)
	logger = slog.New(telemetry.NewTraceLogHandler(logger.Handler()))
	slog.SetDefault(logger)

	if *listen != "" {
		cfg.Server.Listen = config.ApplyListenHost(*listen)
	}
	if cfg.Auth.PasswordHash == "" {
		logger.Warn("auth.password_hash empty: API/UI login waits for the first-run setup wizard (or set it with `mibee-bell hash-password` in config.yaml)")
	}

	db, err := store.Open(cfg.Storage)
	if err != nil {
		logger.Error("storage", "err", err)
		return 1
	}
	var dbCrypto *secret.Cipher
	defer func() { _ = db.Close() }()
	// Channel-credential cipher (data-model.md §4): optional until the
	// operator sets crypto.key; enc: rows fail loudly without it.
	if key := cfg.Crypto.EffectiveKey(); key != "" {
		c, err := secret.FromBase64(key)
		if err != nil {
			logger.Error("crypto.key", "err", err)
			return 1
		}
		db.SetCrypto(c)
		dbCrypto = c
	}
	if err := db.Migrate(context.Background()); err != nil {
		logger.Error("migrate", "err", err)
		return 1
	}
	// mail quota backend (#72): the smtp account pool's calendar counters
	// and min-interval stamps are store-backed so they survive restarts —
	// the provider side counts real sends regardless of restarts.
	channel.SetMailQuota(db)
	channel.SetClawSessions(db) // experimental clawbot reply contexts (store-backed)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Windows service mode (#63): the SCM stop request arrives as a change
	// request, not a signal — the service wrapper cancels THIS context via
	// the registered hook. The tray never runs in service mode: the SCM owns
	// the process lifecycle.
	svcMode := desktop.IsServiceMode()
	if svcMode {
		desktop.RegisterServiceStop(stop)
	}

	// First-boot seed (ADR-014)
	if err := seed.Run(ctx, db, cfg, logger); err != nil {
		logger.Error("seed", "err", err)
		return 1
	}

	node := cfg.Mesh.NodeName
	if node == "" {
		if hn, err := os.Hostname(); err == nil {
			node = hn
		}
	}

	// Ecosystem discovery identity (LAN discovery contract): first-boot
	// UUID persisted in the meta table — stable across restarts, upgrades and
	// IP changes; it is the client-side binding anchor. instanceName prefers an
	// explicit server.device_name and falls back to the host name.
	deviceID, err := discovery.EnsureDeviceID(ctx, db, logger)
	if err != nil {
		logger.Error("device identity", "err", err)
		return 1
	}
	instanceName := cfg.Server.DeviceName
	if instanceName == "" {
		instanceName = node
	}
	// Discovery mesh keys (LAN discovery contract): ONLY an explicit
	// mesh.cluster_id is announced — deriving ids from the member set proved
	// unreliable across nodes (joint-testing 2026-11-10: node names vs
	// peer spellings diverge), and diverging ids in one mesh are worse than
	// none. Standalone/mesh-without-id instances leave both empty.
	meshClusterID, meshClusterName := discovery.MeshDiscoveryKeys(
		cfg.Mesh.Enabled, cfg.Mesh.ClusterID, cfg.Mesh.ClusterName)
	if cfg.Mesh.Enabled && meshClusterID == "" {
		logger.Warn("mesh: cluster_id not set — discovery announcements " +
			"will NOT carry mesh keys (App shows members as standalone); " +
			"set mesh.cluster_id to the same value on every node")
	}
	bellIdentity := &discovery.Identity{
		Service: discovery.ServiceName, Name: instanceName, Ver: version, ID: deviceID,
		Mesh: meshClusterID, MeshName: meshClusterName,
	}

	// Federation M1 (P2 design §2.3): cross-site silence control plane. The
	// pusher exists only when this station aggregates others (sites set);
	// the accept side is a plain config read inside the API handler and
	// stays off unless federation.accept.enabled.
	federationOrigin := cfg.Federation.Origin
	if federationOrigin == "" {
		federationOrigin = node
	}
	var fedPusher *federation.Pusher
	if len(cfg.Federation.Sites) > 0 {
		fedPusher = federation.NewPusher(federationOrigin, cfg.Federation.Sites, logger)
	}

	// SSE hub: runner + dispatcher publish, /api/stream subscribes
	hub := api.NewHub(512)
	if fedPusher != nil {
		// Federated push outcomes: SSE panel + Prometheus (cross-site panel, #125).
		fedPusher.WithResultHook(func(site, op string, ok bool, errMsg string) {
			res := "ok"
			if !ok {
				res = "error"
			}
			metrics.FederationPushes.WithLabelValues(site, res).Inc()
			hub.Publish("federation", map[string]any{"site": site, "op": op, "ok": ok, "error": errMsg, "at": time.Now().UnixMilli()})
		})
	}

	// The event bus exists before the mesh so lifecycle events (node_down)
	// flow through the same sink + pipeline as any source.
	bus := eventbus.New(1024)

	// Mesh HA (ADR-029): all-active cluster, claim leases, dead-man switch.
	var meshNode *mesh.Node
	if cfg.Mesh.Enabled {
		meshNode = mesh.New(mesh.Config{
			BindAddr: "0.0.0.0", NodeName: node, BindPort: cfg.Mesh.BindPort,
			Peers: cfg.Mesh.Peers, Bus: bus, DB: db, Logger: logger,
		})
		if err := meshNode.Start(); err != nil {
			logger.Error("mesh start failed", "err", err)
			return 1
		}
		logger.Info("mesh enabled", "node", node, "bind_port", cfg.Mesh.BindPort, "peers", cfg.Mesh.Peers)
	}

	// Renderer (SMTP bodies share the HTML wrapper)
	renderer := &render.Renderer{}
	channel.SetBodyRenderer(renderer.HTML)

	// Dispatcher (delivery worker pool)
	disp := dispatch.New(dispatch.Config{
		Store: db, Logger: logger, Renderer: renderer,
		OnEvent: func(kind string, payload any) {
			hub.Publish(kind, payload)
			if m, ok := payload.(map[string]any); ok {
				if ch, _ := m["channel"].(string); ch != "" {
					if st, _ := m["status"].(string); st != "" {
						metrics.Deliveries.WithLabelValues(ch, st).Inc()
					}
				}
			}
		},
		// Settle the per-subscriber fan-out ledger: queued rows become
		// sent/failed only when the dispatcher reaches a terminal outcome.
		OnDeliveryResult: func(notificationID string, subscriptionID int64, outcome string) {
			cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := db.UpdateRecipientOutcome(cctx, notificationID, subscriptionID, outcome); err != nil {
				logger.Warn("subscription ledger settle failed", "notification_id", notificationID, "subscription_id", subscriptionID, "err", err)
			}
		},
	})
	if meshNode != nil {
		// atomic check-and-take lease: no check-then-claim window (#115)
		disp.SetClaimGate(meshNode.TryClaim, nil)
	}
	if err := disp.Reload(ctx); err != nil {
		logger.Error("channels load", "err", err)
		return 1
	}

	// Per-person subscriptions (P2): a notification that passed every gate
	// fans out to the matching subscribers after the rule's own channels;
	// quiet-hours summaries go out when each subscriber's window ends.
	subLoc := time.Local
	if tz := cfg.Render.Timezone; tz != "" {
		if l, err := time.LoadLocation(tz); err == nil {
			subLoc = l
		} else {
			logger.Warn("subscription timezone invalid, falling back to local", "tz", tz)
		}
	}
	subsSvc := subscription.New(subscription.Config{DB: db, Logger: logger, Location: subLoc, Lang: cfg.Render.DefaultLang, Dispatcher: disp})
	if err := subsSvc.Reload(ctx); err != nil {
		logger.Error("subscriptions load", "err", err)
		return 1
	}
	if meshNode != nil {
		// TryClaim acquires and broadcasts in one step (no separate claim)
		subsSvc.SetClaimGate(meshNode.TryClaim, nil)
	}
	subsDone := make(chan struct{})
	go func() {
		subsSvc.Run(ctx, subscription.FlushInterval)
		close(subsDone)
	}()

	// Shared config lock for hot settings (#116): every runtime loop reads
	// live config under cfgMu so settings PUTs take effect without restart.
	cfgMu := &sync.RWMutex{}
	hotMu := &sync.Mutex{}

	// Retention: daily prune per ADR-020, windows configurable via
	// storage.retention ("30d" style, "0" = keep forever; defaults
	// events 30d / notifications 90d / deliveries 30d / stale_sources 30d —
	// the last one purges entryless sources idle past the window, the
	// owner-ruled dynamic cleanup complementing the graph's 7-day fold).
	retentionOf := func(s, def string) time.Duration {
		d, err := config.ParseRetention(s)
		if err != nil {
			logger.Warn("invalid retention value, using default", "value", s, "default", def, "err", err)
			d, _ = config.ParseRetention(def)
		}
		return d
	}
	retentionDone := make(chan struct{})
	go func() {
		defer close(retentionDone)
		run := func() {
			cfgMu.RLock()
			evRet := retentionOf(cfg.Storage.Retention.Events, "30d")
			noRet := retentionOf(cfg.Storage.Retention.Notifications, "90d")
			dlRet := retentionOf(cfg.Storage.Retention.Deliveries, "30d")
			staleRet := retentionOf(cfg.Storage.Retention.StaleSources, "30d")
			cfgMu.RUnlock()
			cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if evRet > 0 {
				if n, err := db.DeleteEventsOlderThan(cctx, time.Now().Add(-evRet).UnixMilli()); err != nil {
					logger.Warn("events retention failed", "err", err)
				} else if n > 0 {
					logger.Info("retention pruned events", "count", n)
				}
			}
			if dlRet > 0 {
				if _, err := db.DeleteDeliveriesOlderThan(cctx, time.Now().Add(-dlRet).UnixMilli()); err != nil {
					logger.Warn("deliveries retention failed", "err", err)
				}
			}
			if noRet > 0 {
				cutoff := time.Now().Add(-noRet).UnixMilli()
				if _, err := db.DeleteRecipientsOlderThan(cctx, cutoff); err != nil {
					logger.Warn("subscription ledger retention failed", "err", err)
				}
				if _, err := db.DeleteNotificationsOlderThan(cctx, cutoff); err != nil {
					logger.Warn("notifications retention failed", "err", err)
				}
			}
			// Dynamic source cleanup (owner ruling 2026-12-28): entryless
			// sources idle past storage.retention.stale_sources are dead
			// test/legacy data — purge their notifications + events.
			if staleRet > 0 {
				toks, err := db.ListIngestTokens(cctx)
				if err != nil {
					logger.Warn("stale-source cleanup failed listing tokens", "err", err)
				} else {
					keep := make([]string, 0, len(toks))
					for _, tk := range toks {
						if tk.DefaultSource != "" {
							keep = append(keep, tk.DefaultSource)
						}
					}
					if n, err := db.PurgeStaleSources(cctx, keep, time.Now().Add(-staleRet).UnixMilli()); err != nil {
						logger.Warn("stale-source cleanup failed", "err", err)
					} else if n > 0 {
						logger.Info("retention purged stale entryless sources", "sources", n)
					}
				}
			}
		}
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				run()
			}
		}
	}()

	// Escalation sweeper: fires → notify escalate_to channels and @persons
	esc := pipeline.NewService(db, logger, nil)
	esc.OnFire = func(fctx context.Context, e store.Escalation) {
		n, err := db.GetNotification(fctx, e.NotificationID)
		if err != nil {
			logger.Warn("escalation notification missing", "id", e.NotificationID, "err", err)
			return
		}
		escalateTo := []string{}
		if n.RuleID > 0 {
			if rl, err := db.GetRule(fctx, n.RuleID); err == nil {
				escalateTo = rl.EscalateTo
			}
		}
		// the source event gives the delivery its pairing key (incident
		// channels resolve by it later, the mesh claim gate needs it) and
		// source/snapshot context; a purged event degrades to none
		ev, err := db.GetEvent(fctx, n.EventID)
		if err != nil || ev == nil {
			logger.Warn("escalation event missing, dispatching with ledger/notification context", "event_id", n.EventID, "err", err)
			// The event may have been pruned by retention: carry the
			// escalation's dedup key and the notification's source context
			// forward so @-subscription expansion and incident close still
			// have what they need (never a nil ev downstream).
			ev = &bellapi.Event{
				ID: n.EventID, DedupKey: e.DedupKey,
				Source: n.Source, SourceRef: n.SourceRef,
			}
		}
		// escalate_to entries may name a subscription with @ — the person
		// is paged at their own destination, quiet hours bypassed
		targets := subsSvc.EscalationExpansion(fctx, n, ev, escalateTo)
		logger.Warn("escalation dispatching", "notification_id", n.ID, "targets", len(targets))
		disp.NotifyTargets(fctx, n, targets, ev)
		hub.Publish("escalation", map[string]any{"notification_id": n.ID, "dedup_key": e.DedupKey})
	}
	escDone := make(chan struct{})
	go func() {
		esc.Run(ctx, 30*time.Second)
		close(escDone)
	}()

	// Runtime HTTP enrichment (M9, ADR-028): register config-driven
	// http_enrich instances and append them after the built-in gates.
	preChain, postChain, preDispatch := pipeline.DefaultChains()
	for _, ep := range cfg.Enrich {
		if ep.Disabled {
			continue
		}
		timeout := ep.TimeoutSeconds
		if timeout == 0 {
			timeout = 10
		}
		p := pipeline.NewHTTPEnricher(pipeline.EnricherConfig{
			Name: ep.Name, URL: ep.URL, Headers: ep.Headers,
			Timeout: time.Duration(timeout) * time.Second,
		})
		pipeline.RegisterIfAbsent(p)
		logger.Info("http_enrich enabled", "name", ep.Name, "url", ep.URL, "stage", ep.Stage)
		switch ep.Stage {
		case "pre_route":
			preChain = append(preChain, p.Name())
		case "post_route":
			postChain = append(postChain, p.Name())
		default:
			preDispatch = append(preDispatch, p.Name())
		}
	}
	// AI analyzers (M10, ADR-028 axis three): built by buildAIResources so
	// settings saves can hot-swap analyzers/budget/rewrite without restart.
	analyzers, l2Providers, evtBudget, err := buildAIResources(cfg, dbCrypto, logger)
	l2Mu := &sync.RWMutex{}
	if err != nil {
		logger.Error("ai configuration", "err", err)
		return 1
	}

	// Annotate-tier text rewrite (ai-roadmap v0.2.x): off by default; the
	// original notification stays persisted either way.
	if rw := ai.NewRewriter(ai.RewriteConfig{
		Enabled:      cfg.AI.Rewrite.Enabled,
		Instructions: cfg.AI.Rewrite.Instructions,
	}, l2Providers); rw != nil {
		disp.SetRewriter(rw)
		logger.Info("ai rewrite enabled", "providers", len(l2Providers))
	}

	// Pipeline runner
	// Per-event pipeline ceiling = base 5s + declared analyzer timeouts
	// (pipeline.Budget) — a cloud L2 analyzer legitimately taking 10-30s
	// must not be clamped. It bounds every run: bus events (sink below) and
	// deferred deliveries (the runner's own sweep).

	// Mesh status fingerprint publisher: SSE mesh panel refreshes when the
	// member/claim view changes (and once at startup).
	if meshNode != nil {
		go func() {
			last := ""
			tick := time.NewTicker(10 * time.Second)
			defer tick.Stop()
			for {
				st := meshNode.Status()
				if b, err := json.Marshal(st); err == nil {
					if string(b) != last {
						last = string(b)
						hub.Publish("mesh", st)
					}
				}
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
				}
			}
		}()
	}
	runner := pipeline.NewRunner(pipeline.Config{
		Store: db, Logger: logger, Lang: cfg.Render.DefaultLang, Esc: esc,
		EventBudget: evtBudget,
		OutcomeHook: func(o pipeline.Outcome) {
			// L0 gate drops / degraded fallbacks reach the live flow graph (#125).
			if o.Outcome == "dropped" || o.Outcome == "degraded" {
				hub.Publish("gate", o)
			}
		},
		AI:       aiRunnerConfig(cfg, analyzers, bus, node),
		PreRoute: preChain, PostRoute: postChain, PreDispatch: preDispatch,
		OnNotify: func(nctx context.Context, n *store.Notification, ev *bellapi.Event, rl *rule.Rule) {
			metrics.NotificationsTotal.WithLabelValues(n.Severity).Inc()
			hub.Publish("notification", n)
			var targets []dispatch.Target
			if rl != nil {
				// a recovery of an escalated episode also reaches escalate_to
				targets = dispatch.ChannelTargets(pipeline.DeliveryTargets(nctx, db, ev, rl))
			}
			// subscribers after the rule's channels: a destination the rule
			// already reaches is delivered once
			targets = append(targets, subsSvc.Expand(nctx, n, ev)...)
			if len(targets) > 0 {
				// traced dispatch: channel spans join this notification's trace
				disp.NotifyTargets(nctx, n, targets, ev)
			}
		},
	})

	// Cooldown deferral sweeper: a firing that re-opened an alert inside a
	// cooldown window is held (persisted) and delivered when the window ends.
	deferDone := make(chan struct{})
	go func() {
		runner.RunDeferred(ctx, pipeline.DeferredSweepInterval)
		close(deferDone)
	}()

	// Event bus → sink: persist every event, then run the pipeline under
	// evtBudget. Queue (1024, drop-oldest) absorbs a stall; the budget caps burn.
	sinkDone := make(chan struct{})
	go func() {
		bus.Consume(ctx, func(ev *bellapi.Event) {
			ictx, cancel := context.WithTimeout(context.Background(), evtBudget)
			defer cancel()
			metrics.EventsIngested.WithLabelValues(ev.Source).Inc()
			if err := db.InsertEvent(ictx, ev); err != nil {
				logger.Error("event sink insert failed", "event_id", ev.ID, "err", err)
				return
			}
			runner.Handle(ictx, ev)
		})
		close(sinkDone)
	}()

	// HTTP surface
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		dbErr := db.Ping(2 * time.Second)
		status := "ok"
		if dbErr != nil {
			status = "degraded"
		}
		_, _ = fmt.Fprintf(w, `{"status":%q,"service":"mibee-bell","version":%q}`+"\n", status, version)
	})
	mux.Handle("/metrics", metrics.Handler())

	// Ingest tokens (ADR-034): DB is the source of truth, loaded into the
	// hot registry — the management API adds/removes tokens live (the yaml
	// list only seeds the table on first boot).
	tokReg := webhook.NewRegistry()
	if rows, err := db.ListIngestTokens(ctx); err != nil {
		logger.Error("load ingest tokens", "err", err)
		return 1
	} else {
		entries := make(map[string]webhook.Entry, len(rows))
		for _, t := range rows {
			entries[t.Token] = webhook.Entry{Source: t.DefaultSource, BotSecret: t.BotSecret, Protocols: t.Protocols}
		}
		tokReg.ReplaceEntries(entries)
		logger.Info("ingest tokens loaded", "count", len(entries))
	}
	// Universal hook entry: /hook/{token} feature-detects the payload
	// shape (Bell envelope, Alertmanager, Grafana, PagerDuty, ntfy/Gotify,
	// Bark, feishu/wecom/dingtalk robots) and answers in that protocol's
	// envelope; acceptance is gated by the entry's per-token protocol set.
	mux.Handle("/hook/", hook.New(tokReg, bus, node))
	// Dead man's switch (migration 005): beat endpoint + watchdog. The
	// runner always starts — zero monitored tokens means one cheap scan
	// query per 30s tick; opting in is per-token (heartbeat_timeout_s).
	mux.Handle("/api/ingest/heartbeat/", beat.New(tokReg, db, bus, node).WithHook(func(source, state string) {
		hub.Publish("heartbeat", map[string]any{"source": source, "state": state, "at": time.Now().UnixMilli()})
	}))
	go heartbeat.NewRunner(db, bus, node, logger).WithHook(func(source, name, state string) {
		hub.Publish("heartbeat", map[string]any{"source": source, "name": name, "state": state, "at": time.Now().UnixMilli()})
	}).Run(ctx, 30*time.Second)
	// Daily digest (P0-3): reads live config under cfgMu (hot settings).
	digestRun := digest.NewRunner(db, cfg.Render.Timezone, logger, func() digest.Config {
		cfgMu.RLock()
		defer cfgMu.RUnlock()
		return digest.Config{
			Enabled: cfg.Digest.Enabled, Hour: cfg.Digest.Hour,
			Channels: cfg.Digest.Channels, MinCount: cfg.Digest.MinCount,
			Lang: cfg.Render.DefaultLang,
		}
	})
	go digestRun.Run(ctx)

	// Scheduled channel health probe (P0-2): restartable on settings save.
	var healthCancel context.CancelFunc
	var healthRunner *channelcheck.Runner
	startHealthCheck := func(c config.Config) {
		hotMu.Lock()
		defer hotMu.Unlock()
		if healthCancel != nil {
			healthCancel()
			healthCancel = nil
		}
		iv := c.HealthCheck.ValidatedInterval()
		if iv <= 0 {
			return
		}
		hctx, cancel := context.WithCancel(ctx)
		healthCancel = cancel
		healthRunner = channelcheck.NewRunner(db, bus, node, logger,
			time.Duration(c.HealthCheck.ValidatedTimeout())*time.Second)
		go healthRunner.Run(hctx, time.Duration(iv)*time.Second)
		logger.Info("channel health check enabled", "interval_s", iv)
	}
	startHealthCheck(cfg)

	// Experimental clawbot session poller (research 2026-12): the stateful
	// half of the clawbot channel -- polls each enabled bot's inbound stream
	// so the adapter finds a live 24h reply context in the store. Core-owned
	// loop; channel adapters stay stateless per the extension contract.
	go clawpoll.NewRunner(db, logger).Run(ctx, 15*time.Second)

	// MQTT + email ingest: restartable on settings save (#116 hot config).
	var ingestCancel context.CancelFunc
	var subscribers []*mqtt.Subscriber
	startIngest := func(c config.Config) {
		hotMu.Lock()
		defer hotMu.Unlock()
		if ingestCancel != nil {
			ingestCancel()
			ingestCancel = nil
		}
		for _, sub := range subscribers {
			sub.Stop()
		}
		subscribers = nil
		ictx, cancel := context.WithCancel(ctx)
		ingestCancel = cancel
		for _, b := range c.Ingest.MQTT {
			pw, err := mqtt.ResolvePassword(dbCrypto, b.Password)
			if err != nil {
				logger.Error("mqtt broker skipped", "broker", b.Broker, "err", err)
				continue
			}
			b.Password = pw
			sub := mqtt.New(b, bus, node, logger)
			sub.Start()
			subscribers = append(subscribers, sub)
		}
		if c.Ingest.Email != nil {
			ep, err := email.New(*c.Ingest.Email, dbCrypto, bus, logger)
			if err != nil {
				logger.Error("email ingest skipped", "err", err)
			} else {
				go ep.Run(ictx)
			}
		}
	}
	startIngest(cfg)

	// root: embedded SPA (the former Bark-compat root catch-all moved to
	// the token-authed /hook entry's path form)
	uiHandler := web.Handler()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/hook/") || p == "/healthz" || p == "/metrics" {
			http.NotFound(w, r)
			return
		}
		uiHandler.ServeHTTP(w, r)
	})

	// Management API + auth (only when a password hash is configured)
	// Management API mounts unconditionally: on a fresh install (no
	// password hash yet) the first-run setup endpoints must be reachable,
	// or the UI would dead-end on a login wall with no way in. Every
	// authed route stays locked regardless — with an empty hash the auth
	// manager verifies nothing, so only setup-status/setup answer.
	{
		apiCfg := api.Config{
			DB: db, Hub: hub, Password: cfg.Auth.PasswordHash,
			Auth: auth.New(cfg.Auth.PasswordHash, node),
			OnReload: func() {
				// rule/channel/subscription edits: rebuild delivery targets and
				// the live subscription list
				if err := disp.Reload(context.Background()); err != nil {
					logger.Warn("channels reload failed", "err", err)
				}
				if err := subsSvc.Reload(context.Background()); err != nil {
					logger.Warn("subscriptions reload failed", "err", err)
				}
			},
			BaseCfg:  &cfg,
			CfgPath:  *configPath,
			Identity: bellIdentity,
			Outcomes: runner.RecentOutcomes,
			CfgMu:    cfgMu,
			OnConfigChanged: func(section, hot string) {
				if section != "settings" {
					return
				}
				cfgMu.RLock()
				cur := cfg
				cfgMu.RUnlock()
				switch hot {
				case "otel", "telemetry":
					applyTelemetryHot(ctx, cur, &otelShutdown)
				case "ai":
					an, l2s, budget, err := buildAIResources(cur, dbCrypto, logger)
					if err != nil {
						logger.Error("hot AI reload failed", "err", err)
						return
					}
					// Reuse the exact startup AI config builder so hot-reloaded
					// analyzers keep the breaker self-alert and budget hooks (#149).
					runner.ReloadAI(aiRunnerConfig(cur, an, bus, node), budget)
					l2Mu.Lock()
					l2Providers = l2s
					l2Mu.Unlock()
					if rw := ai.NewRewriter(ai.RewriteConfig{
						Enabled: cur.AI.Rewrite.Enabled, Instructions: cur.AI.Rewrite.Instructions,
					}, l2ProvidersFrom(an)); rw != nil {
						disp.SetRewriter(rw)
					} else {
						disp.SetRewriter(nil)
					}
					logger.Info("AI settings applied hot")
				case "render":
					runner.SetLang(cur.Render.DefaultLang)
					subsSvc.SetLocale(timezoneLocation(cur.Render.Timezone, logger), cur.Render.DefaultLang)
					logger.Info("render settings applied hot", "lang", cur.Render.DefaultLang)
				case "healthchk", "health_check":
					startHealthCheck(cur)
				case "ingest":
					startIngest(cur)
				}
				// digest & retention read cfgMu live on their next tick
			},
			FederationSites: func() ([]config.FederationSite, []federation.SiteStatus) {
				if fedPusher == nil {
					return nil, nil
				}
				return fedPusher.Sites(), fedPusher.Statuses()
			},
			OnSilenceFederated: func(op string, s store.Silence) {
				if fedPusher == nil {
					return
				}
				// delete travels content-matched (row ids never line up
				// across stations); upsert carries no id at all.
				id := int64(0)
				if op != "delete" {
					id = s.ID
				}
				fedPusher.PushSilence(op, federation.WireSilence{
					ID: id, Match: s.Match,
					StartsAt: s.StartsAt.UnixMilli(), EndsAt: s.EndsAt.UnixMilli(),
					Cron: s.CronExpr, Comment: s.Comment,
				})
			},
			AIStatus: runner.AIStatus,
			AIQuery: func(ctx context.Context, q string, sources []string, prev *ai.QueryFilter, prevQuestion string) (ai.QueryFilter, error) {
				return ai.NLQueryFilter(ctx, l2Providers, q, time.Now(), sources, prev, prevQuestion)
			},
			QuerySessions: ai.NewQuerySessions(),
			AICorrelate: func(ctx context.Context, clusters []ai.CorrelateCluster) {
				cfgMu.RLock()
				lang := cfg.Render.DefaultLang
				cfgMu.RUnlock()
				l2Mu.RLock()
				providers := l2Providers
				l2Mu.RUnlock()
				ai.AnnotateCauses(ctx, providers, clusters, lang)
			},
			DigestTick: digestRun.Tick,
		}
		if meshNode != nil {
			mn := meshNode
			apiCfg.OnSilenceChange = func(op string, s store.Silence) {
				switch op {
				case "upsert":
					mn.BroadcastSilenceUpsert(s)
				case "delete":
					mn.BroadcastSilenceDelete(s)
				}
			}
			apiCfg.MeshStatus = func() any { return mn.Status() }
		}
		apiCfg.IngestTokens = tokReg
		apiH := api.New(apiCfg)
		apiH.Register(mux)
	}

	// live gauges
	metrics.RegisterGaugeFunc("bell_events_dropped_total_gauge", "Events dropped by the bounded bus (gauge mirror).", func() float64 {
		return float64(bus.Dropped())
	})
	metrics.RegisterGaugeFunc("bell_escalation_pending", "Pending escalation timers.", func() float64 {
		n, _ := db.EscalationsPending(context.Background())
		return float64(n)
	})

	srv := &http.Server{Addr: cfg.Server.Listen, Handler: telemetry.HTTPMiddleware("tcp", mux), ReadHeaderTimeout: 5 * time.Second}
	tcpLn, err := listenTCP(cfg.Server.Listen)
	if err != nil {
		logger.Error("http server listen", "addr", cfg.Server.Listen, "err", err)
		return 1
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(tcpLn) }()

	// fnOS unified gateway (optional): a second listener on a Unix socket,
	// wrapped with the gateway-identity middleware. Only requests arriving
	// here trust the X-Trim-* headers — the TCP listener serves the same
	// mux WITHOUT the wrapper, so the headers stay untrusted there.
	var gwSrv *http.Server
	if cfg.Server.UnixSocket != "" {
		_ = os.Remove(cfg.Server.UnixSocket) // stale socket from an unclean stop
		ln, err := new(net.ListenConfig).Listen(context.Background(), "unix", cfg.Server.UnixSocket)
		if err != nil {
			logger.Error("gateway unix socket", "path", cfg.Server.UnixSocket, "err", err)
			return 1
		}
		// fnOS unified-gateway socket: the gateway process runs under a
		// different user than this app's dedicated run-as user, and the app
		// user cannot chgrp into the gateway's group (same real-box lesson as
		// MiBeeNvr's native package, which re-chmods its 0660 Go socket to
		// 0666 from cmd/main for this exact reason). Tightening to 0660 here
		// breaks desktop-embedded gateway SSO on real fnOS boxes, so keep
		// group+other write on this one socket only: the enclosing root-owned
		// app directory (/vol1/@appcenter/<name>) is the access boundary,
		// gateway requests are gated by GatewayAuthMiddleware, and neither
		// the TCP listener nor any config/database file is widened.
		// This is the one deliberate 0666 in the audit; do not copy it.
		if err := os.Chmod(cfg.Server.UnixSocket, 0o666); err != nil { // #nosec G302 -- deliberate: fnOS gateway connects cross-user; app dir is the boundary
			logger.Warn("gateway unix socket chmod", "err", err)
		}
		gwSrv = &http.Server{
			Handler:           telemetry.HTTPMiddleware("gateway", api.GatewayAuthMiddleware(api.StripGatewayPrefix(mux))),
			ReadHeaderTimeout: 5 * time.Second,
		}
		go func() { errCh <- gwSrv.Serve(ln) }()
		logger.Info("gateway unix socket listening", "path", cfg.Server.UnixSocket)
	}

	// LAN ecosystem discovery (LAN discovery contract): announce
	// _mibee-bell._tcp. Best-effort by design — multicast-restricted
	// networks or a resident avahi on 5353 just means no announcement; the
	// App still reaches us via the well-known endpoint and manual entry.
	var mdnsReg *discovery.MDNSRegistrar
	if cfg.Server.Discovery.MDNS.MDNSEnabled() {
		apiPort, perr := discovery.APIPort(cfg.Server.Listen)
		if perr != nil {
			logger.Warn("discovery: mdns skipped", "err", perr)
		} else {
			mdnsReg = discovery.NewMDNSRegistrar(deviceID, instanceName, apiPort, discovery.TLSEnabled(cfg.Server.BaseURL), meshClusterID)
			if err := mdnsReg.Start(); err != nil {
				logger.Warn("discovery: mdns start failed", "err", err)
				mdnsReg = nil
			}
		}
	}
	logger.Info("mibee-bell listening",
		"addr", cfg.Server.Listen, "version", version, "storage", cfg.Storage.Driver,
		"mqtt_brokers", len(subscribers), "api", cfg.Auth.PasswordHash != "")

	// Desktop tray (#62): Windows interactive sessions and Linux desktop
	// sessions (DISPLAY/WAYLAND/DBus detected) get a tray icon — open the
	// web UI, open the data folder, quit gracefully. darwin ships a tray
	// only in `-tags darwin_tray` cgo builds (the plain CGO-free build has
	// the stub); headless installs (systemd/deb/rpm/fpk/Docker) never see
	// it. Quit cancels the serve context → the same graceful cascade as
	// Ctrl+C.
	darwinTray := runtime.GOOS == "darwin" && desktop.TraySupported()
	var trayStop func()
	trayRun := func() {}
	trayStarted := false
	if !svcMode && desktop.ShouldRunTray(os.Getenv, desktop.TrayOptions{
		OS: runtime.GOOS, ServiceMode: svcMode, NoTray: *noTray,
		TrayCapable: desktop.TraySupported(),
	}) {
		uiURL := desktop.UIBaseURL(cfg.Server.Listen, cfg.Server.BaseURL)
		cfgDir, derr := filepath.Abs(filepath.Dir(*configPath))
		if derr != nil {
			cfgDir = "."
		}
		tstop, trun, terr := desktop.SetupTray(desktop.TrayConfig{
			Icon:    desktop.TrayIcon(),
			Tooltip: "MiBeeBell " + version + " — " + uiURL,
			UIURL:   uiURL,
			DataDir: cfgDir,
			Version: version,
			OnQuit:  stop,
		})
		if terr != nil {
			logger.Warn("tray disabled", "err", terr)
		} else {
			trayStop = tstop
			trayRun = trun
			trayStarted = true
			logger.Info("desktop tray enabled", "ui", uiURL)
		}
	}

	// finish waits for the exit trigger (server error / Ctrl+C / SIGTERM /
	// tray Quit — all cancel ctx), tears the icon down and runs the
	// graceful cascade. Extracted so the darwin path can run it on a
	// background goroutine while main.main sits in the systray loop.
	finish := func() int {
		exit := 0
		select {
		case err := <-errCh:
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("http server", "err", err)
				exit = 1
			}
			// A serve error does not cancel ctx by itself; without stop()
			// the background workers below wait forever on ctx.Done().
			stop()
		case <-ctx.Done():
		}

		if trayStop != nil {
			trayStop() // remove the icon on both exit paths (Ctrl+C and tray Quit)
		}

		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if gwSrv != nil {
			if err := gwSrv.Shutdown(shutdownCtx); err != nil {
				logger.Error("gateway shutdown", "err", err)
			}
			_ = os.Remove(cfg.Server.UnixSocket)
		}
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Error("graceful shutdown", "err", err)
		}
		if mdnsReg != nil {
			if err := mdnsReg.Stop(); err != nil {
				logger.Warn("discovery: mdns shutdown", "err", err)
			}
		}
		for _, sub := range subscribers {
			sub.Stop()
		}
		if ingestCancel != nil {
			ingestCancel()
		}
		if meshNode != nil {
			meshNode.Stop() // clean leave: peers re-gossip without a dead-man alert
		}
		bus.Close()
		select {
		case <-sinkDone:
		case <-time.After(3 * time.Second):
			logger.Warn("event sink did not drain in time")
		}
		disp.Close()
		waitDone := func(name string, ch <-chan struct{}) {
			select {
			case <-ch:
			case <-time.After(3 * time.Second):
				logger.Warn("shutdown timed out", "worker", name)
			}
		}
		waitDone("escalation", escDone)
		waitDone("cooldown_deferrals", deferDone)
		waitDone("subscriptions", subsDone)
		waitDone("retention", retentionDone)
		// flush remaining spans before exit (ADR-033; noop when OTel is off)
		if cfg.Otel.Enabled && otelShutdown != nil {
			flushCtx, fcancel := context.WithTimeout(context.Background(), 3*time.Second)
			if err := otelShutdown(flushCtx); err != nil {
				logger.Warn("otel flush", "err", err)
			}
			fcancel()
		}
		logger.Info("bye")
		return exit
	}

	if trayStarted && darwinTray {
		// server lifecycle on a background goroutine; main.main sits in
		// the systray loop above (NSApplication main-thread requirement,
		// #62) until the cascade's trayStop() quits it, then we reap the
		// exit code. LockOSThread pins main to THE process main thread —
		// the Go scheduler would otherwise be free to migrate it, and
		// AppKit's [NSApp run] is main-thread-only.
		res := make(chan int, 1)
		go func() { res <- finish() }()
		runtime.LockOSThread()
		trayRun()
		return <-res
	}
	if trayStarted {
		go trayRun() // Windows/Linux: loop on its own goroutine
	}
	return finish()
}

// runHashPassword implements the `mibee-bell hash-password` subcommand:
// reads the password from stdin and prints a bcrypt hash for config.yaml.
func runHashPassword(args []string) int {
	fs := flag.NewFlagSet("hash-password", flag.ExitOnError)
	password := fs.String("password", "", "password (omit to read from stdin)")
	_ = fs.Parse(args)

	pass := *password
	if pass == "" {
		fmt.Fprint(os.Stderr, "password: ")
		sc := bufio.NewScanner(os.Stdin)
		if !sc.Scan() {
			fmt.Fprintln(os.Stderr, "no password provided")
			return 1
		}
		pass = sc.Text()
	}
	if pass == "" {
		fmt.Fprintln(os.Stderr, "empty password not allowed")
		return 1
	}
	hash, err := config.HashPassword(pass)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println(`{"password_hash":"` + hash + `"}`)
	return 0
}

// runEncryptConfig implements `mibee-bell encrypt-config`: with no
// crypto.key configured it generates one (paste into config.yaml or
// export MIBEEBELL_KEY); with a key present it rewrites any plaintext
// channel credentials in the database as enc: ciphertext (data-model.md §4).
func runEncryptConfig(args []string) int {
	fs := flag.NewFlagSet("encrypt-config", flag.ExitOnError)
	configPath := fs.String("config", "config.yaml", "config file path")
	_ = fs.Parse(args)

	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		return 1
	}
	key := cfg.Crypto.EffectiveKey()
	if key == "" {
		fmt.Println("# no crypto.key configured — generated one:")
		fmt.Println("#   1) add the two lines below to config.yaml (or export MIBEEBELL_KEY)")
		fmt.Println("#   2) re-run: mibee-bell encrypt-config -config config.yaml")
		fmt.Println("crypto:")
		fmt.Printf("  key: %s\n", base64.StdEncoding.EncodeToString(secret.NewKey()))
		return 0
	}
	c, err := secret.FromBase64(key)
	if err != nil {
		fmt.Fprintln(os.Stderr, "crypto.key:", err)
		return 1
	}
	db, err := store.Open(cfg.Storage)
	if err != nil {
		fmt.Fprintln(os.Stderr, "storage:", err)
		return 1
	}
	defer func() { _ = db.Close() }()
	if err := db.Migrate(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "migrate:", err)
		return 1
	}
	db.SetCrypto(c)
	channels, fields, err := db.EncryptChannelSecrets(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, "encrypt:", err)
		return 1
	}
	if channels == 0 {
		fmt.Println("all channel credentials were already encrypted (or none stored)")
		return 0
	}
	fmt.Printf("encrypted %d credential field(s) across %d channel(s)\n", fields, channels)
	return 0
}

// buildAIResources constructs the L1/L2 analyzers and the per-event budget
// from a config snapshot; called at boot and on every AI settings save (hot).
func buildAIResources(cfg config.Config, dbCrypto *secret.Cipher, logger *slog.Logger) ([]bellapi.Analyzer, []*ai.OpenAICompat, time.Duration, error) {
	var analyzers []bellapi.Analyzer
	if d := cfg.AI.Decision; d.Enabled && d.Embedded {
		dec, err := embedded.NewDecision(d.MinConfidence)
		if err != nil {
			return nil, nil, 0, fmt.Errorf("embedded decision model: %w", err)
		}
		analyzers = append(analyzers, dec)
		logger.Info("ai analyzer enabled", "tier", 1, "name", "embedded",
			"model", embedded.ModelName, "daily_budget", cfg.AI.DailyBudget)
	} else if d := cfg.AI.Decision; d.Enabled && d.BaseURL != "" {
		analyzers = append(analyzers, ai.NewDecisionAnalyzer(ai.DecisionConfig{
			Name: d.Name, BaseURL: d.BaseURL, Model: d.Model,
			Timeout: time.Duration(d.TimeoutSeconds) * time.Second,
			Question: ai.DecisionQuestion{
				Instructions: d.Instructions, Criteria: d.Criteria, DowngradeChoices: d.DowngradeChoices,
			},
			MinConfidence: d.MinConfidence,
		}))
		logger.Info("ai analyzer enabled", "tier", 1, "name", d.Name,
			"base_url", d.BaseURL, "model", d.Model, "daily_budget", cfg.AI.DailyBudget)
	}
	var l2Providers []*ai.OpenAICompat
	for _, p := range cfg.AI.Providers {
		key := p.APIKey
		if strings.HasPrefix(key, secret.Prefix) {
			if dbCrypto == nil {
				return nil, nil, 0, fmt.Errorf("ai.providers: api_key is %s but no crypto.key configured", secret.Prefix)
			}
			plain, err := dbCrypto.Decrypt(key)
			if err != nil {
				return nil, nil, 0, fmt.Errorf("ai.providers: decrypt api_key failed: %w", err)
			}
			key = plain
		}
		timeout := time.Duration(p.TimeoutSeconds) * time.Second
		if p.TimeoutSeconds == 0 {
			timeout = ai.DefaultTimeout
		}
		l2 := ai.NewOpenAICompat(ai.ProviderConfig{
			Name: p.Name, BaseURL: p.BaseURL, APIKey: key, Model: p.Model,
			Lang: p.Lang, Timeout: timeout,
		})
		analyzers = append(analyzers, l2)
		l2Providers = append(l2Providers, l2)
		logger.Info("ai analyzer enabled", "tier", 2, "name", p.Name, "model", p.Model,
			"daily_budget", cfg.AI.DailyBudget)
	}
	return analyzers, l2Providers, pipeline.Budget(5*time.Second, analyzers), nil
}

func l2ProvidersFrom(analyzers []bellapi.Analyzer) []*ai.OpenAICompat {
	var out []*ai.OpenAICompat
	for _, a := range analyzers {
		if p, ok := a.(*ai.OpenAICompat); ok {
			out = append(out, p)
		}
	}
	return out
}

func timezoneLocation(tz string, logger *slog.Logger) *time.Location {
	if tz == "" {
		return time.Local
	}
	l, err := time.LoadLocation(tz)
	if err != nil {
		logger.Warn("subscription timezone invalid, falling back to local", "tz", tz)
		return time.Local
	}
	return l
}

// applyTelemetryHot swaps the OTel exporter on settings save. OTel's global
// tracer provider is a delegating proxy, so live tracers pick up the new
// provider without restarting the process.
func applyTelemetryHot(ctx context.Context, cfg config.Config, prev *telemetry.ShutdownFunc) {
	if *prev != nil {
		sctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_ = (*prev)(sctx)
		cancel()
		*prev = nil
	}
	shutdown, err := telemetry.Setup(ctx, telemetry.Options{
		Enabled: cfg.Otel.Enabled, Endpoint: cfg.Otel.Endpoint, Protocol: cfg.Otel.Protocol,
		Insecure: cfg.Otel.Insecure, Headers: cfg.Otel.Headers, SampleRatio: cfg.Otel.SampleRatio,
		ServiceName: cfg.Otel.ServiceName, ServiceVer: version,
	})
	if err != nil {
		slog.Warn("hot telemetry setup failed", "err", err)
		return
	}
	*prev = shutdown
}
