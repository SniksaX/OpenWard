package wardbell

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// rejectDuplicateKeys rejects duplicate object keys in the named top-level
// sections before encoding/json can silently overwrite them.
func rejectDuplicateKeys(data []byte, sections ...string) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return nil
	}
	for _, section := range sections {
		raw, ok := top[section]
		if !ok {
			continue
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		token, err := decoder.Token()
		if err != nil {
			continue
		}
		if delim, ok := token.(json.Delim); !ok || delim != '{' {
			continue
		}
		seen := make(map[string]bool)
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				break
			}
			key, ok := keyToken.(string)
			if !ok {
				break
			}
			if seen[key] {
				return fmt.Errorf("wardbell: duplicate %s key %q", section, key)
			}
			seen[key] = true
			var value json.RawMessage
			if err := decoder.Decode(&value); err != nil {
				break
			}
		}
	}
	return nil
}
