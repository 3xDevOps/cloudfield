package ops

// dailyOnly offers fields to the assistant only while the server's
// assistant-actions option is on, with assistant-access.
func (o Op) dailyOnly(fields ...string) Op {
	o.dailyFields = append(append([]string(nil), o.dailyFields...), fields...)
	return o
}
