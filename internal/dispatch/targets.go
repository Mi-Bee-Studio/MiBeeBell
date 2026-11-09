package dispatch

import (
	"encoding/json"
	"maps"
	"strings"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Target is one delivery destination: a channel as configured (a rule's
// broadcast), or — for a subscriber — the channel with that person's
// recipient fields laid over it (channel.ApplyOverrides): the channel's
// server and credentials, their own ntfy topic / address / chat id.
// SubscriptionID tags the audit rows (0 = no subscriber).
type Target struct {
	Channel        string
	Overrides      map[string]string
	SubscriptionID int64
}

// ChannelTargets wraps plain channel names (a rule's channels).
func ChannelTargets(names []string) []Target {
	out := make([]Target, 0, len(names))
	for _, n := range names {
		out = append(out, Target{Channel: n})
	}
	return out
}

// key identifies the physical destination: the channel name alone, or the
// name plus the canonical override set. Blank overrides do not count.
func (t Target) key() string {
	ov := map[string]string{}
	for k, v := range t.Overrides {
		if v = strings.TrimSpace(v); v != "" {
			ov[k] = v
		}
	}
	if len(ov) == 0 {
		return t.Channel
	}
	b, _ := json.Marshal(ov) // map keys marshal sorted: canonical
	return t.Channel + "\x00" + string(b)
}

// effectiveOverrides drops blank overrides and those equal to the
// channel's own value, so a subscriber addressing the channel's default
// recipient shares the channel's destination (and its queue).
func effectiveOverrides(base, overrides map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range overrides {
		v = strings.TrimSpace(v)
		if v == "" || base[k] == v {
			continue
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// chanRow is an enabled channel's type and decrypted config: subscriber
// targets are built from it.
type chanRow struct {
	typ string
	cfg map[string]string
}

// derivedTarget is a live subscriber destination (channel + overrides) with
// its own queue: a person's broken address retries and fails on its own
// worker, never stalling the shared channel's queue. Its health stays in
// memory — one bad address must not mark the whole channel degraded.
type derivedTarget struct {
	ch        bellapi.Channel
	channel   string
	overrides map[string]string
	lastUse   time.Time
}

// derivedIdleTTL closes subscriber queues nobody used for a day (an edited
// or deleted subscription leaves its old destination behind); checked on
// Reload, which every rule/channel/subscription edit triggers.
const derivedIdleTTL = 24 * time.Hour

func cloneOverrides(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	return maps.Clone(m)
}
