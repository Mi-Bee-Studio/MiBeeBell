package pipeline

import (
	"fmt"
	"sort"
	"sync"

	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// registry maps processor names to instances. Built-ins register via init();
// third-party plugins register the same way (ADR-028).
var (
	registryMu sync.RWMutex
	registry   = map[string]bellapi.Processor{}
)

// Register adds a processor; duplicate names panic (init-time bug).
func Register(p bellapi.Processor) {
	registryMu.Lock()
	defer registryMu.Unlock()
	if _, dup := registry[p.Name()]; dup {
		panic(fmt.Sprintf("pipeline: duplicate processor name %q", p.Name()))
	}
	registry[p.Name()] = p
}

// RegisterIfAbsent adds a processor unless the name is taken; built-in
// gates use it so multiple Runners (tests) do not clash.
func RegisterIfAbsent(p bellapi.Processor) {
	registryMu.Lock()
	defer registryMu.Unlock()
	if _, dup := registry[p.Name()]; !dup {
		registry[p.Name()] = p
	}
}

// Lookup finds a processor by name.
func Lookup(name string) (bellapi.Processor, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	p, ok := registry[name]
	return p, ok
}

// Names lists registered processors (sorted, for /api/v1/extensions).
func Names() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make([]string, 0, len(registry))
	for n := range registry {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
