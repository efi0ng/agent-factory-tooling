package run

import (
	"fmt"
	"strings"

	"github.com/efi0ng/agent-factory-tooling/internal/review/config"
	"github.com/efi0ng/agent-factory-tooling/internal/review/findings"
	"github.com/efi0ng/agent-factory-tooling/internal/review/testrun"
)

// writerFooter tells the harness where to write its findings and its catching tests, and what shape the findings have.
// With one entry it names that folder; with several it names each folder and the format its tests are in.
func writerFooter(findingsPath string, entries []config.Test) string {
	where := fmt.Sprintf("Write each correctness finding's catching test under %s in the clone; its \"test\" is that test's id as the test runner names it.\n", entries[0].Dir)
	if len(entries) > 1 || entries[0].Format != config.FormatPytest {
		var b strings.Builder
		b.WriteString("Write each correctness finding's catching test in one of these folders of the clone, in the format its runner reads; its \"test\" is that test's id as the test runner names it:\n")
		for _, e := range entries {
			switch e.Format {
			case config.FormatGoTest:
				fmt.Fprintf(&b, "- %s: Go tests (`go test`); the id is `<the test package's import path>::<TestName>` (a subtest `TestName/sub`)\n", e.Dir)
			default:
				fmt.Fprintf(&b, "- %s: pytest tests; the id is `path::name`\n", e.Dir)
			}
		}
		where = b.String()
	}
	return fmt.Sprintf("\n\n## Where to write\n\nWrite your findings as JSON to %s, shaped like this:\n\n```json\n%s\n```\n\n%s\n\n%s", findingsPath, findings.Schema, findings.Form, where)
}

// triageInput is the second pass's whole input: its prompt, the claims the tests were aimed at (the writer's prompt),
// the failing tests and their output, and where to write the verdicts.
func triageInput(triagePrompt, writerPrompt string, failing []string, reports []testrun.Report, verdictsPath string) string {
	var b strings.Builder
	b.WriteString(triagePrompt)
	b.WriteString("\n## The claims the tests were aimed at (the writer's prompt)\n\n" + writerPrompt)
	b.WriteString("\n## The failing tests (their code is in the catch folder)\n\n" + strings.Join(failing, "\n"))
	b.WriteString("\n\n## Their output\n\n" + testrun.FailureOutput(reports, 20000))
	fmt.Fprintf(&b, "\n\n## Where to write the verdicts\n\n%s, as JSON: [{\"test\": \"<id>\", \"verdict\": \"code_bug|wrong_test|undecided\", \"evidence\": \"<why a code bug>\", \"reason\": \"<why a wrong test, or what could not be checked>\"}]\n", verdictsPath)
	return b.String()
}
