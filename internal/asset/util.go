package asset

import (
	"fmt"
)

func defaultString(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func fieldIndex(prefix string, index int, suffix string) string {
	return fmt.Sprintf("%s.%d.%s", prefix, index, suffix)
}
