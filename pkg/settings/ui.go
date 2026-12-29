package settings

// PatchUI merges only the fields a window changed into the latest
// config. Objects merge recursively, arrays and scalar values replace, and
// null removes a setting so the UI can use its default again.
func (s *Settings) PatchUI(patch map[string]any) {
	s.UI = mergeSettings(s.UI, patch)
}

func mergeSettings(current, patch map[string]any) map[string]any {
	if current == nil {
		current = make(map[string]any)
	}
	for key, value := range patch {
		if fields, ok := value.(map[string]any); ok {
			previous, _ := current[key].(map[string]any)
			child := mergeSettings(previous, fields)
			if len(child) == 0 {
				delete(current, key)
			} else {
				current[key] = child
			}
		} else if value == nil {
			delete(current, key)
		} else {
			current[key] = value
		}
	}
	return current
}
