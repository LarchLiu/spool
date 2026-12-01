package taskflow

// Page is shared by all clients. A cursor identifies a visible object, never an
// offset into another user's hidden sessions or project resources.
type Page[T any] struct {
	Items []T    `json:"items"`
	Next  string `json:"next_cursor"`
}

func Paginate[T any](values []T, after string, limit int, key func(T) string) Page[T] {
	if limit < 1 || limit > 100 {
		limit = 100
	}
	start := 0
	if after != "" {
		start = len(values)
		for i, v := range values {
			if key(v) == after {
				start = i + 1
				break
			}
		}
	}
	end := start + limit
	if end > len(values) {
		end = len(values)
	}
	result := Page[T]{Items: values[start:end]}
	if end < len(values) && end > start {
		result.Next = key(values[end-1])
	}
	return result
}
