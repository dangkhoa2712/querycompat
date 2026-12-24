package check

import "fmt"

// Severity orders findings by how sure querycompat is that deployed code breaks.
type Severity int

const (
	// Note is something the user should know that is not a problem in itself,
	// such as a query that could not be checked.
	Note Severity = iota
	// Warning is a change that breaks deployed code only for some data.
	Warning
	// Error is a change that breaks deployed code.
	Error
)

func (s Severity) String() string {
	switch s {
	case Error:
		return "error"
	case Warning:
		return "warning"
	}
	return "note"
}

// Finding is one thing querycompat has to say about a query.
type Finding struct {
	Severity Severity
	Query    Query
	Message  string
}

// compare reports how a query that works on the base schema behaves on the
// head schema. baseErr and headErr are the database's refusals to prepare the
// query, if any.
func compare(q Query, base *Shape, baseErr error, head *Shape, headErr error) []Finding {
	if baseErr != nil {
		return []Finding{{Note, q, "not checked: the query could not be prepared on the base schema either (" + baseErr.Error() + ")"}}
	}
	if headErr != nil {
		return []Finding{{Error, q, "fails on the new schema: " + headErr.Error()}}
	}

	var out []Finding
	add := func(s Severity, format string, args ...any) {
		out = append(out, Finding{s, q, fmt.Sprintf(format, args...)})
	}

	if len(base.Params) != len(head.Params) {
		add(Error, "takes %d parameter(s) on the new schema, %d before", len(head.Params), len(base.Params))
	} else {
		for i := range base.Params {
			if base.Params[i] != head.Params[i] {
				add(Error, "parameter $%d changes type from %s to %s", i+1, base.Params[i], head.Params[i])
			}
		}
	}

	if len(base.Columns) != len(head.Columns) {
		add(Error, "returns %d column(s) on the new schema, %d before", len(head.Columns), len(base.Columns))
		return out
	}
	for i, b := range base.Columns {
		h := head.Columns[i]
		switch {
		case b.Name != h.Name:
			add(Error, "result column %d is %q on the new schema, %q before", i+1, h.Name, b.Name)
		case b.Type != h.Type:
			add(Error, "result column %q changes type from %s to %s", b.Name, b.Type, h.Type)
		case b.FromTable && h.FromTable && b.NotNull && !h.NotNull:
			add(Warning, "result column %q is no longer NOT NULL; deployed code that scans it into a non-null type fails on NULL", b.Name)
		}
	}
	return out
}
