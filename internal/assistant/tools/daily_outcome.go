package tools

// IsDaily reports whether method is a daily write, which runs only from a
// card and whose reply's error, whatever else it holds, is its failure.
func IsDaily(method string) bool {
	return dailyMethods[method]
}
