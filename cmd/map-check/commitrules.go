package main

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// rulesFile is the project's values for the commit-message rules, read from the TOML file `--rules` names. The
// tool holds no project's values; every field is required, so a typo or a missing key stops the run (exit 2)
// instead of loosening a rule.
type rulesFile struct {
	IssueLine        string   `toml:"issue_line"`          // regexp the last line of an agent's message must match
	IssueKey         string   `toml:"issue_key"`           // regexp for one issue key, as a closing word may be followed by
	ClosingWords     []string `toml:"closing_words"`       // words that close an issue when followed by a key
	CompletesWords   []string `toml:"completes_words"`     // closing words allowed for a key other than the plan's (may be empty)
	PlanBranch       string   `toml:"plan_branch"`         // regexp on the branch; group 1 is the plan's key
	CardCheckedPaths []string `toml:"card_checked_paths"`  // path prefixes a `Card-checked:` commit may change
	AuditPrefix      string   `toml:"audit_branch_prefix"` // branches that may carry `Card-reviewed:` and need no issue line
	AgentAuthor      string   `toml:"agent_author"`        // regexp on the author's email: who the issue-line rules bind
	ExemptSubject    string   `toml:"exempt_subject"`      // regexp on the first line: messages the tools write in a fixed form
}

// commitRules is rulesFile with its patterns compiled.
type commitRules struct {
	issueLine, planBranch, agentAuthor, exemptSubject *regexp.Regexp
	closing                                           *regexp.Regexp  // a closing word then a key: group 1 the word, 2 the key
	completes                                         map[string]bool // lower-cased
	cardCheckedPaths                                  []string
	auditPrefix                                       string
}

func loadCommitRules(path string) (commitRules, error) {
	var file rulesFile
	meta, err := toml.DecodeFile(path, &file)
	if err != nil {
		return commitRules{}, fmt.Errorf("rules file %s: %w", path, err)
	}
	if undecoded := meta.Undecoded(); len(undecoded) > 0 {
		return commitRules{}, fmt.Errorf("rules file %s: unknown key %s", path, undecoded[0])
	}
	return compileRules(file, path)
}

func compileRules(file rulesFile, path string) (commitRules, error) {
	missing := []string{}
	for key, empty := range map[string]bool{
		"issue_line": file.IssueLine == "", "issue_key": file.IssueKey == "", "closing_words": len(file.ClosingWords) == 0,
		"plan_branch": file.PlanBranch == "", "card_checked_paths": len(file.CardCheckedPaths) == 0,
		"audit_branch_prefix": file.AuditPrefix == "", "agent_author": file.AgentAuthor == "", "exempt_subject": file.ExemptSubject == "",
	} {
		if empty {
			missing = append(missing, key)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		return commitRules{}, fmt.Errorf("rules file %s: missing %s", path, strings.Join(missing, ", "))
	}
	rules := commitRules{cardCheckedPaths: file.CardCheckedPaths, auditPrefix: file.AuditPrefix, completes: map[string]bool{}}
	for _, word := range file.CompletesWords {
		rules.completes[strings.ToLower(word)] = true
	}
	for _, field := range []struct {
		key, pattern string
		into         **regexp.Regexp
	}{
		{"issue_line", file.IssueLine, &rules.issueLine}, {"plan_branch", file.PlanBranch, &rules.planBranch},
		{"agent_author", file.AgentAuthor, &rules.agentAuthor}, {"exempt_subject", file.ExemptSubject, &rules.exemptSubject},
	} {
		re, err := regexp.Compile(field.pattern)
		if err != nil {
			return commitRules{}, fmt.Errorf("rules file %s: %s: %w", path, field.key, err)
		}
		*field.into = re
	}
	if rules.planBranch.NumSubexp() < 1 {
		return commitRules{}, fmt.Errorf("rules file %s: plan_branch needs a group for the plan's key", path)
	}
	words := make([]string, len(file.ClosingWords))
	for i, word := range file.ClosingWords {
		words[i] = regexp.QuoteMeta(word)
	}
	closing, err := regexp.Compile(`(?i)\b(` + strings.Join(words, "|") + `)\b[ \t]*:?[ \t]*(` + file.IssueKey + `)\b`)
	if err != nil {
		return commitRules{}, fmt.Errorf("rules file %s: issue_key: %w", path, err)
	}
	rules.closing = closing
	return rules, nil
}
