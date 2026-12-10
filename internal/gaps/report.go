package gaps

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func writeReport(rep *Report, root string) error {
	data, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(rep.Out, "results.json"), data, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(rep.Out, "summary.md"), []byte(summary(rep, root)), 0o644)
}

func summary(rep *Report, root string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Gap report: %s\n\n", rep.Module)
	fmt.Fprintf(&b, "%d mutants in %s: **%d killed, %d gaps**, %d invalid (do not compile), %d blocked.\n\n",
		len(rep.Mutants), rep.Duration.Round(1e8), rep.Counts[Killed], rep.Gaps, rep.Counts[Invalid], rep.Counts[Blocked])
	b.WriteString("Every gap is closed by a kill or by removing the code; there are no equivalent mutants.\n\n")

	b.WriteString("| Kind | Count |\n|---|---|\n")
	for _, k := range []Kind{Killed, NotReached, Survived, Crashed, Unregistered, Timeout, Invalid, Blocked} {
		if n := rep.Counts[k]; n > 0 {
			gap := ""
			if k.IsGap() {
				gap = " (gap)"
			}
			fmt.Fprintf(&b, "| %s%s | %d |\n", k, gap, n)
		}
	}

	b.WriteString("\n## Oracles\n\n| Oracle | Test | Baseline | Owns |\n|---|---|---|---|\n")
	for _, o := range rep.Oracles {
		fmt.Fprintf(&b, "| `%s` | `%s.%s` | %s | %s |\n", o.ID, o.Package, o.Test, o.Baseline, "`"+strings.Join(o.Owns, "`, `")+"`")
	}

	if len(rep.Notes) > 0 {
		b.WriteString("\n## Notes\n\n")
		for _, n := range rep.Notes {
			fmt.Fprintf(&b, "- %s\n", n)
		}
	}

	if rep.Gaps > 0 {
		b.WriteString("\n## Gaps\n")
		for _, r := range rep.Mutants {
			if !r.Kind.IsGap() {
				continue
			}
			fmt.Fprintf(&b, "\n### #%d %s: `%s:%d` in `%s`\n\n", r.ID, r.Kind, rel(root, r.File), r.Line, r.Func)
			fmt.Fprintf(&b, "Operator `%s`, owned by %s.\n\n", r.Operator, "`"+strings.Join(r.Owners, "`, `")+"`")
			fmt.Fprintf(&b, "```diff\n- %s\n+ %s\n```\n\n", r.Original, r.Replacement)
			fmt.Fprintf(&b, "%s\n", r.Hint)
			if r.Log != "" {
				fmt.Fprintf(&b, "\nLog: `%s`\n", r.Log)
			}
		}
	}

	if len(rep.Unowned) > 0 {
		b.WriteString("\n## Unowned packages\n\nNo oracle owns these packages, so their code is not checked:\n\n")
		for _, u := range rep.Unowned {
			fmt.Fprintf(&b, "- `%s`\n", u)
		}
	}
	return b.String()
}
