package downloads

import "strings"

func object(value any) Object {
	row, _ := value.(Object)
	return row
}

func text(row Object, keys ...string) string {
	for _, key := range keys {
		if value, ok := row[key].(string); ok {
			return value
		}
	}
	return ""
}

func array(row Object, keys ...string) []any {
	for _, key := range keys {
		if value, ok := row[key].([]any); ok {
			return value
		}
	}
	return nil
}

func number(row Object, keys ...string) float64 {
	for _, key := range keys {
		switch value := row[key].(type) {
		case float64:
			return value
		case int64:
			return float64(value)
		}
	}
	return 0
}

func count(row Object, keys ...string) int64 {
	return int64(max(0, number(row, keys...)))
}

func fileExtension(name string) string {
	if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
		return strings.ToLower(name[dot:])
	}
	return ""
}
