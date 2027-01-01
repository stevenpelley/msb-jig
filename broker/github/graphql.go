package github

import (
	"encoding/json"
	"maps"
	"strings"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"

	"github.com/stevenpelley/msb-jig/broker"
)

// mutationCheck decides one mutation from its input argument.
type mutationCheck func(g *Checks, c *broker.Call, in map[string]any) broker.Decision

// mutations is every GraphQL mutation the broker passes, with its check.
// A request may hold queries and at most one mutation; any mutation not
// here is denied.
var mutations = map[string]mutationCheck{
	"createPullRequest":               (*Checks).createPRMutation,
	"updatePullRequest":               (*Checks).updatePRMutation,
	"closePullRequest":                onPR("pullRequestId"),
	"reopenPullRequest":               onPR("pullRequestId"),
	"markPullRequestReadyForReview":   onPR("pullRequestId"),
	"convertPullRequestToDraft":       onPR("pullRequestId"),
	"requestReviews":                  onPR("pullRequestId"),
	"addComment":                      onPR("subjectId"), // only on a pull request: an issue's lookup fails
	"addPullRequestReview":            (*Checks).addReview,
	"submitPullRequestReview":         (*Checks).submitReview,
	"updatePullRequestReview":         inUnsubmitted("pullRequestReviewId"),
	"updatePullRequestReviewComment":  inUnsubmitted("pullRequestReviewCommentId"),
	"addPullRequestReviewThread":      (*Checks).reviewThread,
	"addPullRequestReviewThreadReply": onPR("pullRequestReviewThreadId"),
	"resolveReviewThread":             onPR("threadId"),
	"unresolveReviewThread":           onPR("threadId"),
}

// merges are the mutations that merge or arrange a merge, named so their
// denial says why.
var merges = map[string]bool{"mergePullRequest": true, "enablePullRequestAutoMerge": true,
	"disablePullRequestAutoMerge": true, "enqueuePullRequest": true, "dequeuePullRequest": true, "mergeBranch": true}

// onPR allows a mutation on a pull request from an agent branch: the node
// its input names (field) is the pull request, or one of its review
// threads or reviews, looked up from GitHub.
func onPR(field string) mutationCheck {
	return func(g *Checks, c *broker.Call, in map[string]any) broker.Decision {
		return broker.ExistingFromAgentBranch(g.User, g.nodePRHead(c, val(str(in, field))))
	}
}

// createPRMutation: from an agent branch of the same repository.
func (g *Checks) createPRMutation(_ *broker.Call, in map[string]any) broker.Decision {
	head := val(str(in, "headRefName"))
	if strings.Contains(head, ":") || (in["headRepositoryId"] != nil && in["headRepositoryId"] != in["repositoryId"]) {
		return broker.Deny("pull requests from another repository aren't allowed")
	}
	return broker.AgentBranch(g.User, head)
}

func (g *Checks) updatePRMutation(c *broker.Call, in map[string]any) broker.Decision {
	return onPR("pullRequestId")(g, c, in)
}

// oneTarget refuses an input that names both a pull request and a review:
// only one of them would be looked up, and GitHub may go by the other.
func oneTarget(in map[string]any) broker.Decision {
	if in["pullRequestId"] != nil && in["pullRequestReviewId"] != nil {
		return broker.Deny("give pullRequestId or pullRequestReviewId, not both")
	}
	return broker.Allow()
}

// addReview: as ReviewPR.
func (g *Checks) addReview(c *broker.Call, in map[string]any) broker.Decision {
	return g.newReview(in, g.nodePRHead(c, val(str(in, "pullRequestId"))))
}

// submitReview: as SubmitReview.
func (g *Checks) submitReview(c *broker.Call, in map[string]any) broker.Decision {
	if d := oneTarget(in); !d.Allow {
		return d
	}
	id := str(in, "pullRequestId")
	if id == nil {
		id = str(in, "pullRequestReviewId")
	}
	return g.submittedReview(in, g.nodePRHead(c, val(id)))
}

// reviewThread: a comment on a line, on a pull request from an agent branch
// or in an unsubmitted review. The review has to be named then: GitHub's
// schema doesn't say what it does with a pull request that has none.
func (g *Checks) reviewThread(c *broker.Call, in map[string]any) broker.Decision {
	if d := oneTarget(in); !d.Allow {
		return d
	}
	id := str(in, "pullRequestReviewId")
	if id == nil {
		return onPR("pullRequestId")(g, c, in)
	}
	if onPR("pullRequestReviewId")(g, c, in).Allow {
		return broker.Allow()
	}
	return g.unsubmitted(c, *id)
}

// inUnsubmitted allows a change to a review, or to a comment of one (the
// node field names), while it is unsubmitted, on any pull request.
func inUnsubmitted(field string) mutationCheck {
	return func(g *Checks, c *broker.Call, in map[string]any) broker.Decision {
		return g.unsubmitted(c, val(str(in, field)))
	}
}

func val(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// withDefaults is vars plus the defaults op declares for those missing, as
// GitHub runs it: mutation($e: PullRequestReviewEvent = APPROVE) approves.
func withDefaults(op *ast.OperationDefinition, vars map[string]any) (map[string]any, error) {
	out := maps.Clone(vars)
	if out == nil {
		out = map[string]any{}
	}
	for _, d := range op.VariableDefinitions {
		if _, given := vars[d.Variable]; given || d.DefaultValue == nil {
			continue
		}
		v, err := d.DefaultValue.Value(nil)
		if err != nil {
			return nil, err
		}
		out[d.Variable] = v
	}
	return out, nil
}

// GraphQL parses the document rather than trusting operation names.
// Queries pass (with Owners, those about the owners); a mutation is decided by its entry in mutations. The
// body is read with broker.ReadJSONBody: no "QUERY" beside "query", no
// query in the URL.
func (g *Checks) GraphQL(c *broker.Call) broker.Decision {
	b, err := c.ReadJSONBody()
	if err != nil {
		return broker.Deny("%v", err)
	}
	var gq struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.Unmarshal(b, &gq); err != nil {
		return broker.Deny("bad GraphQL request (GitHub takes no batches)")
	}
	q, err := parser.ParseQuery(&ast.Source{Input: gq.Query})
	if err != nil || len(q.Operations) == 0 {
		return broker.Deny("unparseable GraphQL")
	}
	var muts []*ast.Field
	var mutVars map[string]any
	for _, op := range q.Operations {
		vars, err := withDefaults(op, gq.Variables)
		if err != nil {
			return broker.Deny("GraphQL: bad default of a variable")
		}
		switch op.Operation {
		case ast.Query:
			if d := g.Owners.queryAbout(op, vars); !d.Allow {
				return d
			}
			continue
		case ast.Mutation:
		default:
			return broker.Deny("GraphQL %s isn't on the broker's list", op.Operation)
		}
		for _, s := range op.SelectionSet {
			f, ok := s.(*ast.Field)
			if !ok {
				return broker.Deny("GraphQL mutations with fragments aren't on the broker's list")
			}
			muts, mutVars = append(muts, f), vars
		}
	}
	if len(muts) == 0 {
		return broker.Allow()
	}
	for _, f := range muts {
		if merges[f.Name] {
			return broker.Deny("%s (GraphQL %s)", broker.NeverMerge, f.Name)
		}
	}
	if len(muts) > 1 {
		return broker.Deny("only one GraphQL mutation per request")
	}
	f := muts[0]
	c.Note("mutation", f.Name)
	check := mutations[f.Name]
	if check == nil {
		return broker.Deny("the GraphQL mutation %s isn't on the broker's list", f.Name)
	}
	var in map[string]any
	if a := f.Arguments.ForName("input"); a != nil {
		v, err := a.Value.Value(mutVars)
		if err != nil {
			return broker.Deny("GraphQL mutation %s: bad input", f.Name)
		}
		in, _ = v.(map[string]any)
	}
	if in == nil {
		return broker.Deny("GraphQL mutation %s without input", f.Name)
	}
	if d := check(g, c, in); !d.Allow {
		return d
	}
	return g.mutationAbout(c, f.Name, in)
}
