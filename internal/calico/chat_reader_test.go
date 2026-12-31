package calico

import "net/http"

// Log fixtures without a hub use the node's in-memory reader.
func overviewReaderOf(path, format string) *overviewReader {
	return (*Server)(nil).overviewReaderOf(path, format)
}

func overviewOf(path, format, v string) (chatOverview, bool) {
	r := overviewReaderOf(path, format)
	if r == nil {
		return chatOverview{}, false
	}
	return r.readOverview(v, "")
}

func (r *overviewReader) read(v string) chatOverview {
	o, _ := r.readOverview(v, "")
	return o
}

func (t *transcript) earlierWindow(size, from, before int64, want int) int64 {
	return overviews.earlierWindow(t, size, from, before, want)
}

func earlierMessages(path, format string, from, before int64, want int) ([]*Message, int64) {
	return (*Server)(nil).earlierMessages(path, format, from, before, want)
}

func workSteps(path, format string, from, to int64, block string) []*Message {
	msgs, _ := overviewReaderOf(path, format).workSteps(from, to, block, "")
	return msgs
}

func writeSubagentPage(w http.ResponseWriter, r *http.Request, path, format string, ended bool) {
	(*Server)(nil).writeSubagentPage(w, r, path, format, ended)
}

func logPage(path, format string, from, before int64, want int, raw, live bool) ([]*Message, int64, *Message) {
	return (*Server)(nil).logPage(path, format, from, before, want, raw, live)
}

func (r *overviewReader) page(from, before int64, want int) ([]*Message, int64, *Message) {
	p := r.groupedPage(from, before, want, false)
	return p.Messages, p.Earlier, p.Plan
}
