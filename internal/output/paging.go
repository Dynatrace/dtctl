package output

// Paging connects the shaping printer to a list command's --page-key.
//
// A command that fetched only the page it prints reports it through Served,
// and the printer prints the list as it is. Otherwise the command fetched the
// whole list, and the printer pages it in memory: it skips Offset items, keeps
// Limit, and asks KeyAt for the key of the page after. Either way the flags,
// the output and the context are the same; only the cost differs.
type Paging interface {
	// Served reports whether the command fetched the page itself, and if so
	// the key of the following page ("" on the last page) and the API's count
	// of the whole list (nil when it gives none).
	Served() (next string, total *int, ok bool, err error)
	// Offset is where the in-memory page starts.
	Offset() int
	// KeyAt returns the page key of the in-memory page that starts at offset.
	KeyAt(offset int) (string, error)
	// Command returns the ready-to-run command that prints the page of key.
	Command(key string) string
}
