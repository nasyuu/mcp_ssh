package event

// clonePayload returns an independent copy of src in which every string value
// reachable through the supported container types has been rewritten by the
// bus's Redact hook. The caller's map is never modified and a nil map stays
// nil.
//
// Strings inside map[string]any, []any, []string and map[string]string are
// redacted. Other values are copied by reference because the bus cannot know
// how to copy them. Nesting deeper than maxPayloadDepth is cut off and
// replaced by payloadTooDeep, which also bounds self-referencing payloads.
func (b *Bus) clonePayload(src map[string]any) map[string]any {
	return walkPayload(src, b.redact)
}

// copyPayload returns an independent copy of a payload that was redacted when
// it was published. Retained events handed out by Replay or replayed to a new
// subscription are copied this way, so recipients cannot modify what the bus
// retains and strings are not redacted a second time.
func copyPayload(src map[string]any) map[string]any {
	return walkPayload(src, nil)
}

// walkPayload copies src, passing every string through redact when it is not
// nil. The map's values sit at depth 1.
func walkPayload(src map[string]any, redact func(string) string) map[string]any {
	if src == nil {
		return nil
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = walkValue(v, 1, redact)
	}
	return out
}

// walkValue copies the value of a payload node at the given depth.
func walkValue(v any, depth int, redact func(string) string) any {
	if depth >= maxPayloadDepth {
		return payloadTooDeep
	}
	switch val := v.(type) {
	case string:
		if redact != nil {
			return redact(val)
		}
		return val
	case map[string]any:
		if val == nil {
			return val
		}
		out := make(map[string]any, len(val))
		for k, item := range val {
			out[k] = walkValue(item, depth+1, redact)
		}
		return out
	case []any:
		if val == nil {
			return val
		}
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = walkValue(item, depth+1, redact)
		}
		return out
	case []string:
		if val == nil {
			return val
		}
		out := make([]string, len(val))
		for i, item := range val {
			if redact != nil {
				item = redact(item)
			}
			out[i] = item
		}
		return out
	case map[string]string:
		if val == nil {
			return val
		}
		out := make(map[string]string, len(val))
		for k, item := range val {
			if redact != nil {
				item = redact(item)
			}
			out[k] = item
		}
		return out
	default:
		return v
	}
}
