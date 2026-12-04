# A shared library of service rules: prior art

*Researched 2026-12-04 from the projects' READMEs, docs and example
files, and web searches. Nothing was run. OpenShell at `main` of
`ai-openshell/openshell`, Zentinel's registry as listed that day.*

**Answer: nothing like it exists yet.** Several sandboxes and proxies for
agents keep the credential out of the sandbox and allow or deny by host,
and a few by method and path. One project, now archived, went as deep
into GitHub as our broker does. None ships reusable rule sets per
service, and none has a registry of them. The broker's GitHub and GitLab
providers could be the start of one; this note records what's there and
what such a library would need.

## What our GitHub provider does that others mostly don't

`broker/github/` (with `broker/policy.go`):

- a route table per broker mode, everything unlisted denied;
- GraphQL parsed, mutations allowed only from a table (`graphql.go`);
- git receive-pack's ref updates read, pushes only under
  `refs/heads/agent/<user>/` (`broker/gitproto/`);
- a pull request's real head branch looked up from GitHub before it is
  changed, never taken from the request;
- the credential sent only for listed owners' repositories, others read
  anonymously (`owners.go`);
- merging and approving always refused.

Host allowlists and credential injection are common. The lookups, the
push inspection and the owner scoping are what's rare.

## The projects, closest first

| Project | GitHub rules | Rules written in | Shared rule sets |
|---|---|---|---|
| airlock-cred-proxy (Python, AGPL-3.0) | Nearly ours: REST write allowlist, GraphQL parsed (`graphql-core`) with mutations classified, push refs inspected (a push with any refused ref is refused whole), a PR's real base looked up before a merge, approvals, auto-merge and the merge queue refused, repo allowlist with permissions per repo, GitHub App tokens scoped to one repo | TOML | None; GitHub only. **Archived 2026-10-20**, 1 star |
| OpenShell (`ai-openshell/openshell`, Rust, Apache-2.0, CNCF) | Method, path and GraphQL fields. Its GitHub provider profile is read-only (below) | YAML; Cedar in development builds | Provider profiles in the repository, copied and edited; no registry |
| StrongDM Leash (Apache-2.0) | None documented: Cedar over intercepted system calls and connections | Cedar | None |
| agentcage (Rust, MIT) | Host only. Custom inspectors are sandboxed WebAssembly components | YAML, Wasm | Shares sandbox templates, not rules |
| keycardai/egress-proxy (Go, Apache-2.0, early beta) | Host only. Credential placement per host: a header template, a query parameter, or git's Basic auth | YAML | None |
| Zentinel (reverse proxy) | None. Its registry lists 27 proxy plugins (WAF, auth, GraphQL limits, an AI gateway, a Cedar/OPA "Policy" agent at v0.1.0, marked experimental, which its page says doesn't work with the proxy yet) | Cedar, Rego | A registry of plugins, submitted by GitHub issue; no rule sets per service |
| OPA, Cedar, CEL; Kong's AI gateway; Amazon Bedrock AgentCore Gateway | Engines, no GitHub rules | Rego, Cedar, CEL | None found |

Also seen: mattolson/agent-sandbox (a default-deny sidecar proxy) and
write-ups arguing the same premise as ours, that a GitHub token is not a
permission model for an agent.

On GitHub's side the nearest things are features, not rules we could
reuse: Copilot's coding agent pushes only to `copilot/*` branches and
can't merge, and fine-grained tokens and rulesets do part of the rest on
the server (`enforcement.md`).

## OpenShell's network policy

OpenShell has the audience (22k stars, CNCF) and a format for sharing
rules per service, but the rules are shallow:

- **Provider profiles** (`providers/*.yaml`, imported with `openshell
  provider profile import`) name a service's hosts, the binaries allowed
  to reach them, the credential and how it's sent, and coarse rules.
  `providers/github.yaml`: `access: read-only` on `api.github.com` (REST
  and `/graphql`); on `github.com`, GET, HEAD, OPTIONS and `git-upload-pack`;
  pushes denied by omission; the token as a bearer header; the binaries
  `gh` and `git`. Its header says to copy it and edit the binaries to
  match your image. Nothing is compiled in, and nothing is versioned.
- **Cedar policies** see an HTTP request's method, path and query, its
  GraphQL operation type and fields, and MCP calls. Owner and repo scoping
  is a path pattern (`context.path like("/repos/*/*")`). There's no git
  push inspection and no lookup from the provider, so "only PRs from an
  agent branch" can't be written. Cedar works only in development builds
  (stable gateways reject `.cedar` files), global policies must be YAML,
  and "policy templates are not supported".
- A provider's rules can only withhold its credential, never grant one.

The supervisor middleware (`openshell.md`) is where our checks would run
on OpenShell; a provider profile can't hold them.

## What a library of rule sets would need

1. **Rules that are partly code.** Paths and methods fit data. Lookups
   need a call to the provider, and pushes and GraphQL need parsers. A
   rule set is a route table, named checks and decoders in Go, and
   optionally rewrites (`gitproto.StripPushCaps`). That's the YAML + CEL +
   named Go checks of `transparent-broker.md` ("Declarative rules");
   airlock's TOML and agentcage's Wasm inspectors split it the same way.
   Cedar could decide on facts the checks look up ("may the agent do
   `pr.create` on this resource?"), but CEL beside a route reads better.
   `cedar-plugins.md` designs the Cedar version.
2. **One vocabulary of operations across services.** The routes' `Op`
   names (`pr.create`, `pr.note`, `pr.merge`, `git.push`, `branch.delete`)
   already mean the same on GitHub and GitLab, and `policy.go` holds the
   rules they share. A user writes "never `pr.merge`, `git.push` only into
   my namespace" once, and each service's set maps it to its endpoints.
   OpenShell's `access: read-only` is the coarse version of this. Nobody
   has defined one.
3. **Coverage from the provider's own description.** GitHub publishes its
   REST API as OpenAPI (`github/rest-api-description`). Checking the
   route table against it would list the write endpoints no route covers.
   *Unverified* whether it marks each operation's token permissions.
4. **Fixtures with each set.** Requests in, decisions out, as
   `broker/brokertest/` and `github/owners_e2e_test.go` do. They're what
   lets someone trust a set they didn't write.
5. **A plain registry.** HTTPS Everywhere's rules per site, Sigma rules
   and the OPA Gatekeeper library each worked as one versioned repository
   with a test harness, not a plugin marketplace.

A way to reach more users than a registry of our own: export a GitHub
set as an OpenShell provider profile, or propose that profiles can name
middleware checks. *Not discussed with OpenShell's maintainers.*

## Sources

- airlock-cred-proxy: https://github.com/appletalk/airlock-cred-proxy
  (README, `examples/config.toml`)
- OpenShell: https://github.com/ai-openshell/openshell/ (README,
  `providers/github.yaml`, `examples/`);
  https://docs.nvidia.com/openshell/how-it-works/policies/cedar
- StrongDM Leash: https://leash.strongdm.ai/,
  https://www.strongdm.com/blog/policy-enforcement-for-agentic-ai-with-leash
- agentcage: https://github.com/agentcage/agentcage
- keycardai/egress-proxy: https://github.com/keycardai/egress-proxy
- mattolson/agent-sandbox: https://github.com/mattolson/agent-sandbox
- Zentinel: https://registry.zentinelproxy.io/,
  https://registry.zentinelproxy.io/policy/
- Write-ups: https://blaxel.ai/blog/egress-proxy-api-credentials-ai-agent-sandboxes,
  https://dev.to/radim10/a-github-token-is-not-an-agent-permission-model-4efe
