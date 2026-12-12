package homeassistant

import "sync"

// reads is the method of every operation that changes nothing, made from Operations the first time it is asked for.
var reads = sync.OnceValue(func() map[string]bool {
	out := map[string]bool{}
	for _, op := range Operations {
		if op.Read {
			out[op.Method] = true
		}
	}

	return out
})

// IsRead reports whether a command changes nothing, by its name as a method's (config.device_registry.list). A command this release of the
// package does not know is not a read. A connection made homeassistantws.ReadsOnly(homeassistant.IsRead) refuses every other command unsent.
func IsRead(method string) bool { return reads()[method] }
