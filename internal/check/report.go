package check

import (
	"fmt"
	"io"
	"strings"
)

// WriteText prints a result for people reading a terminal or a CI log. base
// names what the new schema was compared with.
func WriteText(w io.Writer, res *Result, base string) {
	for _, f := range res.Findings {
		fmt.Fprintf(w, "%-8s %s  %s: %s\n", f.Severity, location(f.Query), f.Query.Name, f.Message)
	}
	for _, n := range res.Notes {
		fmt.Fprintf(w, "%-8s %s\n", Note, n)
	}
	if len(res.Findings)+len(res.Notes) > 0 {
		fmt.Fprintln(w)
	}
	fmt.Fprintln(w, summary(res, base))
}

// WriteGitHub prints a result as GitHub Actions workflow commands, so findings
// show up as annotations on the pull request, followed by the text summary.
func WriteGitHub(w io.Writer, res *Result, base string) {
	for _, f := range res.Findings {
		level := "notice"
		switch f.Severity {
		case Error:
			level = "error"
		case Warning:
			level = "warning"
		}
		props := "title=" + escapeProperty("querycompat: "+f.Query.Name)
		if f.Query.File != "" {
			props = "file=" + escapeProperty(f.Query.File) + "," + props
			if f.Query.Line > 0 {
				props = fmt.Sprintf("%s,line=%d", props, f.Query.Line)
			}
		}
		fmt.Fprintf(w, "::%s %s::%s\n", level, props, escapeData(f.Message))
	}
	for _, n := range res.Notes {
		fmt.Fprintf(w, "::notice title=querycompat::%s\n", escapeData(n))
	}
	fmt.Fprintln(w, summary(res, base))
}

func location(q Query) string {
	if q.File == "" {
		return "-"
	}
	if q.Line == 0 {
		return q.File
	}
	return fmt.Sprintf("%s:%d", q.File, q.Line)
}

func summary(res *Result, base string) string {
	if res.Unchanged {
		return fmt.Sprintf("The schema is unchanged from %s; nothing to check.", base)
	}
	errs, warns := res.Count(Error), res.Count(Warning)
	head := fmt.Sprintf("Checked %s from %s against the new schema", plural(res.Checked, "query"), base)
	if errs == 0 && warns == 0 {
		return head + ": all still work."
	}
	return fmt.Sprintf("%s: %s, %s.", head, plural(errs, "error"), plural(warns, "warning"))
}

var (
	dataEscaper     = strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A")
	propertyEscaper = strings.NewReplacer("%", "%25", "\r", "%0D", "\n", "%0A", ":", "%3A", ",", "%2C")
)

func escapeData(s string) string     { return dataEscaper.Replace(s) }
func escapeProperty(s string) string { return propertyEscaper.Replace(s) }
