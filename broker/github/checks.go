package github

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/stevenpelley/msb-jig/broker"
	"github.com/stevenpelley/msb-jig/broker/gitproto"
)

// The checks on the GitHub routes (routes.go).

// --- REST checks ---

// body reads a REST write's JSON object (empty is allowed), with no
// parameters in the URL and no key twice (broker.ReadJSONBody).
func body(c *broker.Call) (map[string]any, broker.Decision) {
	b, err := c.ReadJSONBody()
	if err != nil {
		return nil, broker.Deny("%v", err)
	}
	var m map[string]any
	if b != nil {
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, broker.Deny("an API write's body must be a JSON object")
		}
	}
	return m, broker.Allow()
}

func str(m map[string]any, k string) *string {
	if s, ok := m[k].(string); ok {
		return &s
	}
	return nil
}

func (g *Checks) note(c *broker.Call) { c.Note("repo", c.Var("owner")+"/"+c.Var("repo")) }

// CreatePR: from an agent branch of the same repository, with a tagged
// title.
func (g *Checks) CreatePR(c *broker.Call) broker.Decision {
	g.note(c)
	p, d := body(c)
	if !d.Allow {
		return d
	}
	if p["head_repo"] != nil || p["issue"] != nil {
		return broker.Deny("pull requests from another repository or from an issue aren't allowed")
	}
	head := ""
	if h := str(p, "head"); h != nil {
		head = *h
		if owner, branch, cross := strings.Cut(head, ":"); cross {
			if !strings.EqualFold(owner, c.Var("owner")) {
				return broker.Deny("pull requests from another repository aren't allowed")
			}
			head = branch
		}
	}
	return broker.AgentBranch(g.User, head)
}

// UpdatePR: only a pull request from an agent branch.
func (g *Checks) UpdatePR(c *broker.Call) broker.Decision {
	g.note(c)
	_, d := body(c) // still read: a body the provider would read differently is denied
	if !d.Allow {
		return d
	}
	return broker.ExistingFromAgentBranch(g.User, g.prHead(c))
}

// ExistingPR: reviewers and comments, only on a pull request from an
// agent branch.
func (g *Checks) ExistingPR(c *broker.Call) broker.Decision {
	g.note(c)
	if _, d := body(c); !d.Allow {
		return d
	}
	return broker.ExistingFromAgentBranch(g.User, g.prHead(c))
}

// ReviewPR: a review that comments, never an approval. On a pull request
// that isn't from an agent branch, only an unsubmitted one.
func (g *Checks) ReviewPR(c *broker.Call) broker.Decision {
	g.note(c)
	p, d := body(c)
	if !d.Allow {
		return d
	}
	return g.newReview(p, g.prHead(c))
}

// newReview decides a new review, REST's or GraphQL's, of a pull request
// from branch head. GitHub submits it at once if it has an event, and else
// keeps it, "pending", for its author alone to see.
func (g *Checks) newReview(in map[string]any, head *string) broker.Decision {
	if ev := str(in, "event"); ev != nil && strings.EqualFold(*ev, "APPROVE") {
		return broker.Deny(broker.NeverApprove)
	}
	d := broker.ExistingFromAgentBranch(g.User, head)
	switch {
	case d.Allow || head == nil:
		return d
	case in["event"] != nil:
		return broker.Deny("%s (leave out event)", broker.NeverSubmit)
	}
	return broker.Allow()
}

// SubmitReview: a review of a pull request from an agent branch, never as
// an approval.
func (g *Checks) SubmitReview(c *broker.Call) broker.Decision {
	g.note(c)
	p, d := body(c)
	if !d.Allow {
		return d
	}
	return g.submittedReview(p, g.prHead(c))
}

func (g *Checks) submittedReview(in map[string]any, head *string) broker.Decision {
	if ev := str(in, "event"); ev != nil && strings.EqualFold(*ev, "APPROVE") {
		return broker.Deny(broker.NeverApprove)
	}
	d := broker.ExistingFromAgentBranch(g.User, head)
	if !d.Allow && head != nil {
		return broker.Deny(broker.NeverSubmit)
	}
	return d
}

func (g *Checks) DeleteBranch(c *broker.Call) broker.Decision {
	g.note(c)
	return broker.AgentBranch(g.User, c.Var("branch"))
}

// --- stacks ---

// GitHub's stacked pull requests (the Stacks REST API, which gh stack
// calls): a stack is an ordered list of pull requests, each based on the
// one below it. The agent may make and change stacks of its own pull
// requests only: every pull request in the stack, before and after the
// change, is from an agent branch. Reading stacks is a plain read.

// maxStack bounds the pull requests one stack write names: each is looked
// up from GitHub.
const maxStack = 50

// stackBody reads a stack write's pull_requests: pull request numbers,
// at least one.
func stackBody(c *broker.Call) ([]int, broker.Decision) {
	p, d := body(c)
	if !d.Allow {
		return nil, d
	}
	raw, ok := p["pull_requests"].([]any)
	if !ok || len(raw) == 0 {
		return nil, broker.Deny("a stack write names its pull requests (pull_requests: [numbers])")
	}
	if len(raw) > maxStack {
		return nil, broker.Deny("at most %d pull requests in one stack write", maxStack)
	}
	ns := make([]int, len(raw))
	for i, v := range raw {
		f, ok := v.(float64)
		if !ok || f < 1 || f != float64(int(f)) {
			return nil, broker.Deny("pull_requests holds pull request numbers, not %v", v)
		}
		ns[i] = int(f)
	}
	return ns, broker.Allow()
}

// agentPRs allows only if every pull request numbered in ns is from an
// agent branch of the request's repository, as GitHub reports it.
func (g *Checks) agentPRs(c *broker.Call, ns []int) broker.Decision {
	for _, n := range ns {
		if d := broker.ExistingFromAgentBranch(g.User, g.prHeadOf(c, strconv.Itoa(n))); !d.Allow {
			return broker.Deny("pull request #%d: %s", n, d.Reason)
		}
	}
	return broker.Allow()
}

// CreateStack: a new stack of pull requests from agent branches.
func (g *Checks) CreateStack(c *broker.Call) broker.Decision {
	g.note(c)
	ns, d := stackBody(c)
	if !d.Allow {
		return d
	}
	return g.agentPRs(c, ns)
}

// AddToStack: pull requests from agent branches, added to a stack of them.
func (g *Checks) AddToStack(c *broker.Call) broker.Decision {
	g.note(c)
	ns, d := stackBody(c)
	if !d.Allow {
		return d
	}
	have := g.stackPRs(c)
	if have == nil {
		return broker.Deny("couldn't look up the stack's pull requests")
	}
	return g.agentPRs(c, append(have, ns...))
}

// Unstack: only a stack of pull requests from agent branches.
func (g *Checks) Unstack(c *broker.Call) broker.Decision {
	g.note(c)
	if _, d := body(c); !d.Allow {
		return d
	}
	have := g.stackPRs(c)
	if have == nil {
		return broker.Deny("couldn't look up the stack's pull requests")
	}
	return g.agentPRs(c, have)
}

// --- git ---

var nameRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// GitRepo checks the repository a git path names, and rewrites the path
// to its .git form, so upstream sees one spelling.
func (g *Checks) GitRepo(c *broker.Call) broker.Decision {
	owner, repo := c.Var("owner"), strings.TrimSuffix(c.Var("repo"), ".git")
	if c.R.URL.RawPath != "" || owner == "api" || !nameRE.MatchString(owner) || !nameRE.MatchString(repo) ||
		strings.Contains(owner+"/"+repo, "..") {
		return broker.Deny("not a repository path")
	}
	c.Note("repo", owner+"/"+repo)
	rest := strings.TrimPrefix(c.R.URL.Path, "/"+owner+"/"+c.Var("repo")) // "/info/refs", "/git-upload-pack", …
	c.R.URL.Path = "/" + owner + "/" + repo + ".git" + rest
	return broker.Allow()
}

// GitRefs is the ref advertisement for a fetch or a push (the push itself
// is checked; push options are stripped from the advertisement).
func (g *Checks) GitRefs(c *broker.Call) broker.Decision {
	if svc := c.R.URL.Query().Get("service"); svc != "git-upload-pack" && svc != "git-receive-pack" {
		return broker.Deny("info/refs service %q", svc)
	}
	return g.GitRepo(c)
}

func (g *Checks) Push(c *broker.Call) broker.Decision {
	if d := g.GitRepo(c); !d.Allow {
		return d
	}
	return gitproto.Push(g.User)(c)
}
