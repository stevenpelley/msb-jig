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
- **On OpenShell.** *Unverified* whether its supervisor middleware can add
  entities and actions to its Cedar request; if it can't, these checks
  stay in our middleware, as `rule-library.md` says.

## Sources

- OpenShell's Cedar schema:
  https://github.com/ai-openshell/openshell/blob/main/crates/openshell-policy-cedar-schema/schema/sandbox.cedarschema
- cedar-go: https://github.com/cedar-policy/cedar-go (README, `x/exp/schema/`)
- Cedar: https://docs.cedarpolicy.com/ (schemas, entity tags, validation)
