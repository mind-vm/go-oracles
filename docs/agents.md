# Using go-oracles with coding agents

go-oracles ships an agent skill: [skills/go-oracles](../skills/go-oracles).
It is a workflow (set up, explore, probe, propose laws, write, close gaps,
review) plus an API reference by task. An agent with the skill can find the
code that deserves an oracle, write the oracle, and work through the gap
check's report. You keep the decisions only a human can make. The skill
tells the agent where those are.

## Install the skill

### Claude Code

As a plugin, in one step (Claude Code 2.1.275 or later):

```
/plugin install go-oracles --marketplace mind-vm/go-oracles
```

On older versions, add the marketplace first:

```
/plugin marketplace add mind-vm/go-oracles
/plugin install go-oracles@go-oracles
```

Without the plugin, copy the skill into the project (`.claude/skills/`) or
for all projects (`~/.claude/skills/`). The version below matches the
go-oracles version in your `go.mod`:

```sh
src="$(go list -m -f '{{.Dir}}' github.com/mind-vm/go-oracles)/skills/go-oracles"
mkdir -p .claude/skills && cp -R "$src" .claude/skills/ && chmod -R u+w .claude/skills/go-oracles
```

### Codex and other agents that read Agent Skills

Codex reads skills from `.agents/skills/` in the repository and from
`~/.agents/skills/` for the user. The same `SKILL.md` format works there:

```sh
src="$(go list -m -f '{{.Dir}}' github.com/mind-vm/go-oracles)/skills/go-oracles"
mkdir -p .agents/skills && cp -R "$src" .agents/skills/ && chmod -R u+w .agents/skills/go-oracles
```

### Agents without skills

Add this to the project's `AGENTS.md` (or `CLAUDE.md`, `.cursorrules`, …).
Copy `skills/go-oracles/` into the repository as well, so that the path it
names exists:

```markdown
## Oracle tests

Oracles (`*_oracle_test.go`) judge production code against adopted laws with
go-oracles. Before writing, changing or reviewing one, or acting on an
`oracle-gaps` report, read `skills/go-oracles/SKILL.md` and follow its steps.
Laws you propose get `Status: oracle.Open`; only a human sets `Adopted`.
```

## What to ask for

| Goal | Prompt |
|---|---|
| Find candidates | "Which code in this module deserves an oracle? Use the go-oracles skill, steps 0–2." |
| Draft laws | "Propose laws for `internal/billing` with authority candidates and open questions. Do not write code yet." |
| Write an oracle | "Write the oracle for the adopted law `billing.invoice-total` in `docs/laws.md`." |
| Close gaps | "Run `oracle-gaps ./internal/billing/...` and close the gaps; ask me where a gap needs a contract decision." |
| Review | "Review `billing_oracle_test.go` against the oracle checklist." |
| Concurrency | "`remove-lock` survived in `(*Ledger).Post`. Write a concurrent oracle with `oracle/linearize`." |

## Where you stay in the loop

The skill sends these to you instead of deciding them:

- **Adopting a law.** The agent writes proposed laws as `oracle.Open` or
  `oracle.Observed`, and those do not run. You set `oracle.Adopted` once the
  statement and authority are right.
- **Red laws.** When production and a law disagree, the agent shows the
  shrunk history and the diff. You decide whether production or the law is
  wrong. The agent never "fixes" the model to match production.
- **Gaps that need a contract decision.** Example: "does a refused withdrawal
  return the balance?" The agent brings you the mutant's diff. The answer
  changes the law, then the code ([guide, step 10](guide.md#10-close-gaps)).
- **Gaps it cannot close.** They go into the law's `Limits`, with the reason.

## Output agents can parse

| Source | Format |
|---|---|
| `go test` | a violation contains the line `ORACLE_VIOLATION {"id":"…","checkpoint":"…"}`; oracle errors never do |
| `oracle-gaps` | `.oracle-gaps/results.json`: `oracles` (id, owns, baseline), `unowned` packages, `counts` by kind, and `mutants` (file, line, func, operator, original, replacement, owners, kind, hint, log) |
| `oracle-gaps` | `.oracle-gaps/summary.md`: every gap with its diff and what to add |
| `oracle-gaps` exit code | 0 done, 1 gaps open with `-fail-on-gaps`, 2 refused, 3 internal error |
| `oraclelint` | `go vet`-style diagnostics (`file:line: message`) that say what to change, with the ORC ID where one applies |

## Keeping the skill current

The skill is part of the module, so it is versioned with the library. With
the plugin, `/plugin update go-oracles` fetches the latest. With a copy,
repeat the copy command after `go get -u github.com/mind-vm/go-oracles`.
