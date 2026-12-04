# Request plugins that feed Cedar: a design

*Written 2026-12-04; a design, not built. OpenShell's Cedar schema read at
`main` of `ai-openshell/openshell`; cedar-go v1.9.4 (2026-11-23), its
README and source tree. Nothing was run.*

A plugin runs code on each request it claims and turns the request into a
Cedar authorization request: an action (what is being done), a resource
entity carrying facts it looked up, and a principal with the agent's
identity on the service. Cedar then decides with the user's policies. For
GitHub:

- **a push:** the plugin reads the ref updates and parses each branch name;
- **a pull request change:** it fetches the PR to learn its real head
  branch;
- **identity:** it fetches the credential's login (`GET /user`), so a
  policy can require branches under `agent/<login>/`.

This is the "Declarative rules" design of `transparent-broker.md` with
Cedar in place of CEL: its decoders and lookups become the plugin, and
its CEL predicates become policies.

## What OpenShell's Cedar sees, for comparison

OpenShell's development builds authorize each HTTP request as one action,
`HttpRequest`, on a `NetworkEndpoint` resource (`host`, `port`,
`protocol`, `host_port`). Its context holds:

- `method`, `path`, `command`;
- `query`: the decoded query parameters, as tags of an `HttpQuery` entity
  (`context.query.getTag("k")`). Cedar has records, whose fields the
  schema fixes, and sets, but no map with arbitrary keys, so tags stand in
  for one. A repeated key is evaluated once per combination of values;
- GraphQL: operation type, operation name, top-level fields;
- JSON-RPC and MCP: method, tool name, and two stream flags;
- the calling binary and its ancestors.

There are no headers. Bodies are read only through the GraphQL, JSON-RPC
and MCP parsers, so a REST body (a PR's `head` and `base`) is invisible,
and nothing is looked up from the provider. The facts below are what's
missing.

## The plugin contract

```go
type Plugin interface {
    Name() string
    Schema() string        // a Cedar schema fragment in its own namespace, e.g. GitHub
    Selectors() []Selector // host, methods, path pattern, GraphQL operation type or field
    Translate(ctx context.Context, req *Request, up Upstream) ([]AuthzRequest, error)
}

type AuthzRequest struct {
    Principal, Action, Resource cedar.EntityUID
    Context  cedar.Record
    Entities cedar.EntityMap // the facts it looked up
}
```

- **Selectors, declared up front.** The broker indexes plugins by host
  and method, so a request doesn't cost every plugin's lookups, and the
  validator knows which actions a request can produce. A plugin may still
  return "not mine" for what a selector can't express, such as one
  mutation inside a GraphQL batch.
- **Requests no plugin claims** fall back to a generic action carrying
  method, path and query, like OpenShell's `HttpRequest`. Default deny
  still applies.
- **A list of authorization requests, not one.** The request is allowed
  only if every one is allowed (next section).
- **The route table becomes the plugin's code.** A plugin's Cedar actions
  are our `Op` names (`git.push`, `pr.create`). It keeps the part that
  has to be code: matching routes, parsing pkt-line and GraphQL, calling
  the provider. The decision moves to policy.

## Where Cedar sets the boundary

1. **No quantifiers over sets.** Cedar has `contains`, `containsAll` and
   `containsAny`, but no "every element matches `like`". A push with three
   ref updates can't be checked as a `Set` of refs, so the plugin emits one
   authorization per ref update; likewise one per GraphQL operation.
   OpenShell does the same with repeated query keys.
2. **No string building.** `like` takes only a literal pattern, and Cedar
   has no concatenation or split, so `name like "agent/" + principal.login
   + "/*"` can't be written. The plugin parses the branch and exposes the
   segment (`agent_ns`, `""` when the name isn't `agent/<x>/...`); the
   policy compares `resource.agent_ns == principal.login`. The plugin
   computes what a policy compares.
3. **A policy that errors is skipped.** For a `permit` that fails closed.
   For a `forbid` it fails open: a forbid reading a fact the lookup didn't
   produce would not apply. So policies are validated against the schema,
   and a failed lookup denies the request in Go before Cedar runs.

## GitHub as the example

```cedar
namespace GitHub {
  entity Owner;
  entity Repo in [Owner] { private: Bool };
  entity Agent { login: String };
  entity Branch in [Repo] { name: String, agent_ns: String };
  entity PullRequest in [Repo] { head: Branch, base: String };

  action "write";
  action "git.push"  in [Action::"write"] appliesTo {
    principal: Agent, resource: Branch,
    context: { kind: String }            // create, update or delete
  };
  action "pr.create" in [Action::"write"] appliesTo {
    principal: Agent, resource: PullRequest, context: {}
  };
  action "pr.update" in [Action::"write"] appliesTo {
    principal: Agent, resource: PullRequest, context: {}
  };
  action "pr.merge" appliesTo {
    principal: Agent, resource: PullRequest, context: {}
  };
}
```

```cedar
permit (principal, action == GitHub::Action::"git.push",
        resource in GitHub::Owner::"stevenpelley")
when { resource.agent_ns == principal.login };

permit (principal,
        action in [GitHub::Action::"pr.create", GitHub::Action::"pr.update"],
        resource in GitHub::Owner::"stevenpelley")
when { resource.head.agent_ns == principal.login };

forbid (principal, action == GitHub::Action::"pr.merge", resource);
```

- **Owner scoping from the hierarchy.** Branch is in Repo, and Repo is in
  Owner, so `resource in GitHub::Owner::"..."` covers every branch of that
  owner's repositories.
- **Action groups are the shared vocabulary** of `rule-library.md` (point
  2): a GitLab plugin's actions join the same groups (`write`), and a
  policy on the group covers both services.
- **Left out on purpose:** whether a push is forced. Telling needs each
  ref's commit ancestry, one lookup per ref. Add it when a policy needs it.

## The credential

The plugin runs in the broker, outside the sandbox, so it can use the
credential, but it doesn't hold the token. It gets an `Upstream` from the
broker that adds the credential itself, reaches only the plugin's hosts,
and allows only GET (and GraphQL queries). Lookups then can't write, and
the token can't end up in facts or logs. The same interface serves Go in
the broker's process or a WebAssembly module whose fetch goes through the
host, as agentcage's inspectors do.

- **Identity** (`GET /user`) is cached per credential.
- **A PR's head** is fetched on every request: it's cheap, and a cache
  would open a gap between check and use.
- **The lookup uses the credential the request would get.** A repository
  outside the listed owners is read anonymously, as `owners.go` does now.

## Rewrites stay separate

Changing a request (`gitproto.StripPushCaps`) is a step after the
decision, not part of `Translate`, which only produces facts.

## Open points

- **cedar-go.** v1.9.4 has the authorizer and schema parsing. Its
  validator is experimental (`x/exp/schema`), outside its semantic
  versioning; we'd pin it and run Cedar's own (Rust) validator in CI
  until it settles. Entity tags (`getTag`) appear in its evaluator source;
  *unverified* that the experimental validator types them.
- **Cedar against CEL.** Cedar brings schema validation, its analysis
  tools and action groups as vocabulary; it loses CEL's string functions
  (point 2 above). Both keep the decoders and lookups in reviewed Go.
- **On OpenShell.** Its middleware can't add facts to its Cedar request
  (below, checked 2026-12-04), so on OpenShell these checks stay
  middleware that denies, as `rule-library.md` says.

## OpenShell's plans (checked 2026-12-04)

*From OpenShell's issues, pull requests and RFCs on 2026-12-04; its
GitHub Discussions mention nothing about Cedar. Cedar there is in
development builds only and moving quickly, so recheck before relying on
any of this.*

**Nothing planned matches these plugins.** Their Cedar work:

- **RFC 0020** (Cedar as an alternate sandbox policy language, PR #4564)
  has been in review since October. Its implementation (#5006) is merged
  into development builds only. Before Cedar reaches stable builds they
  want the open questions that change the schema decided, since schema
  changes break policy authors, and the policy prover extended to Cedar
  through Cedar's symbolic compiler (`cedar symcc`).
- **#6088** (opened 2026-11-30): a Cedar policy for the whole gateway,
  composed with each sandbox's own, and single policies added or removed
  by `@id`.
- **#5996** (open): GraphQL arguments and nested fields. It changes the
  YAML and Rego path; neither Cedar schema file is among its files.
- **The reason they adopted Cedar is analysis.** The policy working
  group's parent issue (#4474) puts decidable analysis first: checking
  automatically whether one policy grants only a subset of another.
- **Their Cedar is a fork,** `ai-openshell/cedar`, where the Cedar team
  built `like` matching by segment (upstream proposal cedar-policy/rfcs#115).

**Three things come close:**

1. **Dogwood's "information providers".** RFC 0020 names Dogwood as where
   Cedar leads next. Dogwood extends Cedar with conditions over a history
   of events and with information providers, which its README describes as
   "computed facts (Rhai scripts) injected at evaluation time as guardrail
   context fields"; with its `net` feature a script can call `http_get`.
   That is close to the plugin here. OpenShell's open question about
   Dogwood is which history-based policies come first (approval-gated
   calls, rate limits, session windows), not lookups.
2. **Booleans computed outside Cedar.** Cedar has no "any member of a set
   matches". The Cedar team suggested computing such conditions outside
   Cedar and telling the analyzer how the booleans relate
   (cedar-policy/cedar#2511). RFC 0020 lists it as an open question: "That
   trades some analyzability for coverage, and needs a decision." A
   looked-up fact is the same trade.
3. **A hook before the decision.** RFC 0009 (supervisor middleware) lists
   "pre-policy classification" among possible future phases, out of scope
   for v1. A plugin that produces facts would have to run there.

**Two choices work against plugins:**

1. **Every fact visible to Cedar's analysis.** They extended `like`
   rather than match globs outside Cedar, which RFC 0020 says would make
   those conditions "opaque to Cedar's analysis, which defeats the
   purpose." A fact looked up from GitHub is opaque the same way;
   acceptable to them only if the analyzer treats it as an unknown input.
2. **Middleware sits after the decision, without the credential.** It
   runs once the request is admitted by policy and before credentials are
   injected, and it "never receives OpenShell-managed upstream
   credentials". It can deny, and it emits string metadata that nothing in
   the policy reads. The only credential-visible hook planned is a built-in
   one for request signing (`openshell/sigv4`; #6121 proposes an interface
   for more signers). RFC 0020 rejected Cedar in middleware as "a second
   layer" after the network decision.

**For us:** on OpenShell our GitHub checks would be middleware that
denies, with a credential of its own for lookups, and their results
invisible to policy. A hook before the decision and a decision on #2511
would change that; neither is planned. The useful contribution upstream is
a comment on RFC 0020's #2511 question, with lookups from the provider as
the case.

## Dogwood (checked 2026-12-04)

*From Dogwood's README, its guide (information providers, the provider
schema, the API), `engine.rs`, its issues, the local engine's README, and
crates.io, on 2026-12-04. Nothing was run.*

**The closest existing design, but not one to adopt.** Dogwood is Cedar
plus conditions over a history of events (`formerly within 1h`, `since`,
counts) and information providers, all lowered to plain Cedar whose
`context` fields Dogwood fills at decision time. Amazon's copyright,
Apache-2.0, created July 2026, about 550 stars, with a Lean formal
specification. The repository is a read-only mirror of Amazon's internal
development: issues and feature requests aren't accepted (requests for
TypeScript and Python bindings were closed on that ground). Three engines:

- the reference interpreter in the main repository, "**NOT** intended for
  production use";
- `dogwood-local-engine`, which keeps the history durably on disk, with a
  demo server on Unix sockets;
- the engine behind Amazon Bedrock AgentCore's temporal policies.

Both Rust crates are on crates.io (`dogwood-language` 1.2.1,
`dogwood-local-engine` 1.2.0).

**How a provider works.** A policy calls it like a function, here with
an argument the broker would have to put in the context:

```text
when { GitHub::PrHead(context.pr).agent_ns == principal.login }
```

Lowering replaces the call with `context.providers.<id>` and adds the
provider's declared output type to the Cedar schema, so policies validate
as usual. A provider is a sandboxed Rhai script, or declared without an
implementation so that the caller's code supplies the value through
`ProviderResolver::resolve(name, args)`; the guide names that for "a
service call, a model, a database lookup". Scripts reach the network
only through `http_get`, behind a feature flag, and it speaks only
`http://` (no TLS), so a GitHub lookup would be a resolver.

**Where it doesn't fit:**

1. **Every provider runs for every decision,** including requests no
   policy that uses it applies to; Dogwood doesn't work out which
   policies could match first. A GitHub lookup on every request is what
   our selectors avoid.
2. **Providers must be pure.** Implementations may cache, skip or repeat
   them, and replaying a trace assumes the same answers. A PR's head
   branch is stable, but a lookup isn't pure in that sense.
3. **A provider error is undefined behavior.** The reference interpreter
   happens to deny, but Dogwood says not to rely on it. Our design denies
   in Go before Cedar runs.
4. **Providers return context records, not entities,** and Dogwood hands
   Cedar an empty entity set. The owner hierarchy (`resource in
   GitHub::Owner::"..."`) and the mapping to actions still need our code.
5. **Arguments are values already in the request.** Parsing pkt-line and
   GraphQL still comes first, in our decoders.
6. **Rust, where we're Go.** Using it means a separate process, or the
   same pattern built over cedar-go.

**Worth taking:**

- **The pattern:** facts computed outside Cedar become typed `context`
  fields declared in the schema. It's the trade OpenShell's #2511 question
  weighs, with an Amazon-backed precedent.
- **Its rules for provider output:**
  - outputs have declared types;
  - an output that doesn't match its type is denied before Cedar sees it;
  - enum outputs, so an unexpected value is denied;
  - a default for a missing value is chosen by which policies read it:
    one that disables a `permit` fails closed, one that disables a
    `forbid` lets the request through (point 3 of "Where Cedar sets the
    boundary").
- **History-based rules, later:** "at most N pushes an hour", or
  "`pr.update` only on a PR this agent created", which could replace the
  head-branch lookup with history the broker records, if it keeps that
  history durably.

## Sources

- OpenShell's Cedar schema:
  https://github.com/ai-openshell/openshell/blob/main/crates/openshell-policy-cedar-schema/schema/sandbox.cedarschema
- cedar-go: https://github.com/cedar-policy/cedar-go (README, `x/exp/schema/`)
- Cedar: https://docs.cedarpolicy.com/ (schemas, entity tags, validation)
- OpenShell (2026-12-04): RFC 0020,
  https://github.com/ai-openshell/openshell/pull/4564; issues #4411,
  #4474, #6088, #6121; PR #5996; RFC 0009,
  `rfc/0009-supervisor-middleware/README.md`
- Cedar: https://github.com/cedar-policy/cedar/issues/2511,
  https://github.com/cedar-policy/cedar/issues/2512,
  https://github.com/cedar-policy/rfcs/pull/115
- Dogwood (2026-12-04): https://github.com/dogwood-policy/dogwood (README;
  `dogwood-docs/guide/` pages 00, 05, 07, 10; `dogwood-language/src/engine.rs`;
  issues #9, #10, #11, #15); https://github.com/dogwood-policy/dogwood-local-engine
  (README); crates.io `dogwood-language`, `dogwood-local-engine`
