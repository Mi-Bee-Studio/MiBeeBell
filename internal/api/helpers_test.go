package api

import "encoding/json"

// unmarshalInto is a tiny helper so tests do not repeat error swallowing.
func unmarshalInto(data []byte, v any) error {
	return json.Unmarshal(data, v)
}
