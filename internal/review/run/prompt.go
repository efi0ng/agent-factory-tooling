package run

import (
	"fmt"
	"strings"

	"github.com/efi0ng/agent-factory-tooling/internal/review/findings"
	"github.com/efi0ng/agent-factory-tooling/internal/review/pytest"
)

// writerFooter tells the harness where to write its findings and its catching tests, and what shape the findings have.
func writerFooter(findingsPath, catchDir string) string {
	return fmt.Sprintf("\n\n## Where to write\n\nWrite your findings as JSON to %s, shaped like this:\n\n```json\n%s\n```\n\n"+
		"Write each correctness finding's catching test under %s in the clone; its \"test\" is that test's id as the test runner names it.\n",
		findingsPath, findings.Schema, catchDir)
}

// triageInput is the second pass's whole input: its prompt, the claims the tests were aimed at (the writer's prompt),
// the failing tests and their output, and where to write the verdicts.
func triageInput(triagePrompt, writerPrompt string, failing []string, pytestOut, verdictsPath string) string {
	var b strings.Builder
	b.WriteString(triagePrompt)
	b.WriteString("\n## The claims the tests were aimed at (the writer's prompt)\n\n" + writerPrompt)
	b.WriteString("\n## The failing tests (their code is in the catch folder)\n\n" + strings.Join(failing, "\n"))
	b.WriteString("\n\n## Their output\n\n" + pytest.FailureOutput(pytestOut, 20000))
	fmt.Fprintf(&b, "\n\n## Where to write the verdicts\n\n%s, as JSON: [{\"test\": \"<id>\", \"verdict\": \"code_bug|wrong_test|undecided\", \"evidence\": \"<why a code bug>\", \"reason\": \"<why a wrong test, or what could not be checked>\"}]\n", verdictsPath)
	return b.String()
}
