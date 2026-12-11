package local

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
)

// prEvery is how often GitHub is asked: the list phase runs more often than that and reuses the last answer.
const prEvery = time.Minute

// PRs is the repositories whose pull requests wait on the owner, and the owner's login there.
type PRs struct {
	Repositories []string `toml:"repositories"`
	Owner        string   `toml:"owner"`
}

var issueRe = regexp.MustCompile(`\b[A-Z][A-Z0-9]+-\d+\b`)

// prLines asks `gh` for the open pull requests that are not drafts and that the owner has not approved at their current
// head (a push puts a PR back), one line each. The line's session is the repository, so it is the same from every
// computer; Where is the PR's link.
func prLines(ctx context.Context, run Runner, c PRs) ([]needsyou.Question, error) {
	var out []needsyou.Question
	for _, repo := range c.Repositories {
		r, err := run.Run(ctx, "gh", "pr", "list", "--repo", repo, "--state", "open", "--limit", "50",
			"--json", "number,title,url,isDraft,headRefOid,createdAt,latestReviews")
		if err != nil {
			return nil, err
		}
		if r.Code != 0 {
			return nil, fmt.Errorf("gh pr list %s failed (%d): %s", repo, r.Code, strings.TrimSpace(string(r.Err)))
		}
		var prs []struct {
			Number    int       `json:"number"`
			Title     string    `json:"title"`
			URL       string    `json:"url"`
			IsDraft   bool      `json:"isDraft"`
			Head      string    `json:"headRefOid"`
			CreatedAt time.Time `json:"createdAt"`
			Reviews   []struct {
				Author struct{ Login string } `json:"author"`
				State  string                 `json:"state"`
				Commit struct{ Oid string }   `json:"commit"`
			} `json:"latestReviews"`
		}
		if err := json.Unmarshal(r.Out, &prs); err != nil {
			return nil, fmt.Errorf("gh pr list %s: %w", repo, err)
		}
		for _, p := range prs {
			approved := false
			for _, rv := range p.Reviews {
				approved = approved || (rv.Author.Login == c.Owner && rv.State == "APPROVED" && rv.Commit.Oid == p.Head)
			}
			if p.IsDraft || approved {
				continue
			}
			out = append(out, needsyou.Question{
				Session: "gh:" + repo, AgentKey: fmt.Sprintf("PR-%d", p.Number), Title: fmt.Sprintf("Approve PR #%d", p.Number), Issue: issueRe.FindString(p.Title),
				Why: p.Title, Group: needsyou.GroupNow, Kind: needsyou.KindPR, AskedAt: p.CreatedAt, Where: p.URL,
			})
		}
	}
	return out, nil
}

var prRefRe = regexp.MustCompile(`(?i)\bPR\s*#(\d+)\b|/pull/(\d+)\b`)

// refs are the PR numbers a question's text names.
func prRefs(q needsyou.Question) map[string]bool {
	out := map[string]bool{}
	for _, text := range []string{q.Title, q.Why, q.Issue} {
		for _, m := range prRefRe.FindAllStringSubmatch(text, -1) {
			out[m[1]+m[2]] = true
		}
	}
	return out
}
