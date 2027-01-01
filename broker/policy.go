package broker

import (
	"fmt"
	"strings"
)

// The rules every code-host provider shares. The agent acts for one user,
// and only inside that user's agent namespace:
//
//   - it pushes, and deletes branches, only under refs/heads/agent/<user>/;
//   - it opens merge or pull requests only from those branches;
//   - it changes or comments on only the ones whose source branch is
//     already one of those (looked up from the provider, never trusted
//     from the request; a fork's branch never counts);
//   - on any other merge or pull request it may only write an unsubmitted
//     review, which nobody else sees until a human submits it;
//   - it never merges or approves: a human does.
//
// Reads are allowed. Everything a provider's route table doesn't list is
// denied.

func Allow() Decision                  { return Decision{Allow: true, Reason: "allowed"} }
func Deny(f string, a ...any) Decision { return Decision{Reason: fmt.Sprintf(f, a...)} }

// Read allows a request that only reads.
func Read(*Call) Decision { return Allow() }

// Any allows every request on a route, for providers whose job is
// custody of the credential rather than finer rules (Anthropic, AWS).
func Any(*Call) Decision { return Allow() }

// Never is a check that always denies, for requests listed only so their
// denial says why.
func Never(reason string) Check { return func(*Call) Decision { return Deny("%s", reason) } }

// The reasons merging and approving are denied, on every provider.
const (
	NeverMerge   = "merging is never allowed through the broker; a human merges"
	NeverApprove = "approving is never allowed through the broker"
	// NeverSubmit: on a merge or pull request that isn't from an agent branch.
	NeverSubmit = "a review of someone else's merge or pull request stays unsubmitted; a human submits it"
)

// Namespace is the branch prefix the agent may write under.
func Namespace(user string) string { return "agent/" + user + "/" }

func validUser(user string) bool {
	return user != "" && !strings.ContainsAny(user, "/ \t\n")
}

// AgentRef allows a full ref name only under refs/heads/agent/<user>/.
func AgentRef(user, ref string) Decision {
	if !validUser(user) {
		return Deny("broker misconfigured: no valid user")
	}
	if !ValidRefName(ref) {
		return Deny("invalid ref name %q", ref)
	}
	ns := "refs/heads/" + Namespace(user)
	if !strings.HasPrefix(ref, ns) || len(ref) == len(ns) {
		return Deny("pushes are allowed only under %s", Namespace(user))
	}
	return Allow()
}

// AgentBranch allows a branch name only under agent/<user>/.
func AgentBranch(user, branch string) Decision {
	if branch == "" {
		return Deny("no branch given")
	}
	return AgentRef(user, "refs/heads/"+branch)
}

// ExistingFromAgentBranch allows changing a merge or pull request only if
// its source branch, as the provider reported it, is an agent branch.
// source is nil if the lookup failed; a fork's branch comes as "fork:…",
// which never passes.
func ExistingFromAgentBranch(user string, source *string) Decision {
	if source == nil {
		return Deny("couldn't look up the existing merge request's source branch")
	}
	if !AgentBranch(user, *source).Allow {
		return Deny("only merge requests from %s branches can be changed (this one is from %q)", Namespace(user), *source)
	}
	return Allow()
}

// All returns the first denial among ds, or Allow.
func All(ds ...Decision) Decision {
	for _, d := range ds {
		if !d.Allow {
			return d
		}
	}
	return Allow()
}

// ValidRefName applies git's check-ref-format rules to a full ref name.
func ValidRefName(ref string) bool {
	if !strings.HasPrefix(ref, "refs/") || ref == "@" || strings.HasSuffix(ref, "/") ||
		strings.HasSuffix(ref, ".") || strings.Contains(ref, "..") ||
		strings.Contains(ref, "@{") || strings.Contains(ref, "//") {
		return false
	}
	for _, c := range ref {
		if c < 0x20 || c == 0x7f || strings.ContainsRune(" ~^:?*[\\", c) {
			return false
		}
	}
	for _, comp := range strings.Split(ref, "/") {
		if comp == "" || strings.HasPrefix(comp, ".") || strings.HasSuffix(comp, ".lock") {
			return false
		}
	}
	return true
}

// Ptr returns a pointer to s.
func Ptr(s string) *string { return &s }
