# Fachkonzept: Go Oracles

Oracle-Testing für Go-Applikationen und HTTP-Routes, angelehnt an TanStack Oracles

Stand: 2026-12-10 · Status: Entwurf v0.1 · Arbeitsname: `goracles`

---

## 1. Ziel

Die Go-Codebasis bekommt ein Testframework, mit dem Coding-Agents und Entwickler:

1. **versprochenes Verhalten als Laws** festhalten (Aussage, Authority, Limits),
2. **die echte Implementierung gegen ein unabhängiges Modell** prüfen, auf generierten Operationsfolgen (Histories) mit Shrinking,
3. **die Prüfung selbst prüfen**: Calibrations zeigen, dass bekannte Fehler erkannt werden, Reach zeigt, dass die kritischen Zustände tatsächlich erreicht werden,
4. **Lücken systematisch finden**: Ein Gap-Check mutiert den Produktionscode, der einem Oracle gehört. Jeder Mutant, den kein Law ablehnt, ist eine Lücke, die geschlossen werden muss.

Der wichtigste Use Case ist **HTTP-Routes mit Zustand** (CRUD mit Statusübergängen, Auth, Billing, Quotas, Idempotenz), daneben reine Domain-Services.

### Nicht-Ziele (v1)

- Kein 1:1-Port von `@tanstack/oracles`: Methodik und Begriffe werden übernommen, die API ist Go-idiomatisch.
- Kein Gap-Check für Systeme in anderen Sprachen (Black-Box-Modus siehe 5.4).
- Keine formale Verifikation (TLA+/Lean), kein UI- oder Browser-Testing.

### Abgrenzung zu bestehenden Go-Tools

| Tool | Deckt ab | Fehlt |
|---|---|---|
| `pgregory.net/rapid` | PBT, State Machines, Shrinking | Laws, Calibration, Reach, Gap-Check |
| `gremlins`, `go-mutesting` | Mutation Testing | Kills zählen jede Testfailure, nicht nur Law-Violations; kein Owns-Konzept |
| `anishathalye/porcupine` | Linearizability-Check | Generierung, Modell-Workflow |
| `testing/fuzz` | Coverage-guided Fuzzing | Modell-Vergleich, Stateful Histories |

`goracles` setzt auf **rapid** (Generierung und Shrinking) auf und baut Gap-Check, Calibration, Reach und den Agent-Workflow selbst.

---

## 2. Begriffe

Die Begriffe werden aus dem TanStack-Glossar übernommen. Pro Konzept gibt es genau einen Begriff, ohne Synonyme.

| Begriff | Bedeutung |
|---|---|
| **Law** | Versprochenes Verhalten, so formuliert, dass man eine Observation vorhersagen kann, ohne den Produktionscode zu lesen. |
| **Authority** | Quelle des Laws: API-Spec/Abschnitt oder Entscheidung (wer, wann). Produktionsoutput ist Evidenz, **nie** Authority. |
| **Limits** | Was das Law ausdrücklich **nicht** belegt. |
| **Law Status** | `adopted` (Authority vorhanden und freigegeben), `observed` (Prod tut es, niemand hat es beschlossen), `open` (Frage an Owner). Nur `adopted` erzeugt erwartete Ergebnisse. |
| **History** | Startzustand plus Folge von Aktionen. |
| **Plan** | Konkrete Aktionen aus `Resolve(history)`. Enthält nie erwartete Ergebnisse. |
| **Model** | Pure Funktion: Plan → erwartetes Ergebnis. Unabhängig vom Produktionscode. |
| **Driver** | Führt den Plan gegen den echten Entry Point aus und zeichnet Observations auf. Gibt **nichts** zurück, kann also kein Urteil fällen. |
| **Observation / Trace** | Aufgezeichneter öffentlicher Fakt (reine Daten) an einem Checkpoint; der Trace ist die geordnete Liste. |
| **Check** | Vergleicht Trace und Modell. **Nur der Check** kann eine Violation melden. |
| **Allowed Set** | Menge zulässiger Antworten, wo der Contract Freiheit lässt (z. B. Reihenfolge ohne Sortierung). |
| **Calibration** | Benannte falsche Antwort (korrumpierter Trace oder Mutant-Driver), die ein Law ablehnen muss. |
| **Reach** | Deklarierte Zustände, die eine Constructed History nachweislich betreten muss (über Probes). |
| **Owns** | Produktions-Funktionen/-Pakete, für die ein Oracle verantwortlich ist. Der Gap-Check mutiert nur diese. |
| **Kill / Survivor / Gap** | Mutant von einem Law abgelehnt / von keinem abgelehnt / Survivor = Gap. |

**Grundregel („no exits"):** Es gibt keine „equivalent mutants". Ein Survivor bedeutet: Es fehlt eine History, eine Observation oder ein Law, oder es handelt sich um toten Code. Ein Gap wird nur durch einen Kill oder das Entfernen des Codes geschlossen. Ein nicht schließbarer Gap gilt als Framework-Bug und wird gemeldet.

---

## 3. Architektur

```
goracles/
├── oracle/            Core: Property, Law, Run, Recorder, Verdict, Calibration, Replay
├── oracle/gen/        Helfer für rapid-Generatoren (Histories, Constructed, Enumerated)
├── oracle/httporacle/ HTTP-Driver: Client, Normalisierung, Symbolic IDs, DB-Isolation
├── oracle/probe/      Reach-Probes (No-op ohne Build-Tag `oracleprobe`)
├── oracle/linearize/  (Phase 3) Concurrent Histories via porcupine
├── cmd/oracle-gaps/   Gap-Check-CLI (Mutation, Overlay/Schemata, Report)
├── analysis/oraclelint/  go/analysis-Analyzer (Unabhängigkeit, Pflichtfelder)
└── skills/            SKILL.md für Agents (explore, design, review, gap-loop)
```

Laufzeitfluss pro History:

```
Generator (rapid) → History → Resolve → Plan
                                         ├─► Model(plan)          → Expected
                                         └─► Driver(plan, rec)    → Trace
                                   Check(plan, Expected, Trace)  → Verdict
                                   Verdict=Violation → rapid shrinkt History → Replay-Kommando
```

---

## 4. Core-API (Entwurf)

```go
package oracle

type LawStatus string

const (
	Adopted  LawStatus = "adopted"
	Observed LawStatus = "observed"
	Open     LawStatus = "open"
)

type Law struct {
	Statement string   // "Für jede History gilt: …"
	Authority string   // "docs/api/orders.md#cancel, Entscheidung @maxm 2026-11-02"
	Limits    []string // was NICHT belegt wird
	Status    LawStatus
}

// H = History, P = Plan, E = Expected
type Property[H, P, E any] struct {
	ID   string // stabil, z. B. "orders.cancel-is-final"
	Law  Law
	Owns []string // "example.com/app/internal/orders.(*Service).Cancel", Paket- oder Funktionsebene

	Histories Histories[H]
	Resolve   func(H) P // optional; Default: Identität, wenn H == P

	Model  func(P) E                                     // pure, kein Zugriff auf Owns
	Driver func(ctx context.Context, p P, rec *Recorder) // ruft echten Entry Point
	Check  func(p P, want E, tr Trace) Verdict

	States       []string // deklarierte Zustände (Reach Pflicht für Constructed)
	Measured     []string // nur gemessen
	Calibrations []Calibration[P]
	Bounds       Bounds // Timeout pro History, max. Work-Ratio für Gap-Check
}

type Histories[H any] struct {
	Generated   *rapid.Generator[H]      // Random-Campaign + feste Seeds
	Seeds       []uint64
	Fixed       map[string]H             // Regressionen
	Constructed map[string]Constructed[H] // muss States betreten
	Enumerated  iter.Seq[H]              // Bounded Exhaustiveness
}

type Constructed[H any] struct {
	History H
	Enters  []string // State-Namen aus Property.States
}

type Recorder struct{ /* … */ }

// Observe zeichnet einen öffentlichen Fakt auf. v muss reine Daten sein
// (JSON-serialisierbar, keine Funcs/Channels/Pointer auf Prod-Interna) – zur Laufzeit geprüft.
func (r *Recorder) Observe(checkpoint string, v any)

// Fehler aus Produktion sind Observations, keine Test-Abbrüche.
func (r *Recorder) ObserveErr(checkpoint string, err error)

type Verdict struct {
	Pass       bool
	Checkpoint string
	Diff       string
}

func Pass() Verdict
func Violation(checkpoint, diff string) Verdict
func Differs(checkpoint string, want, got any) Verdict // go-cmp-basiert

type Calibration[P any] struct {
	Name    string // "doppelter Cancel liefert 200 statt 409"
	Law     string // Property.ID, die ablehnen muss
	History string // Name einer Fixed/Constructed History
	Corrupt func(Trace) Trace                                      // Variante A: Trace fälschen
	Driver  func(ctx context.Context, p P, rec *Recorder)          // Variante B: Mutant-Driver
}

// Run registriert die Property als Subtests: seeds/*, random, fixed/*, constructed/*, calibration/*.
func Run[H, P, E any](t *testing.T, p Property[H, P, E])
```

### Verhaltensregeln von `Run`

- `Law.Status != Adopted` lässt den Test mit Hinweis per `t.Skip` aus. Das Law zählt dann nicht als Schutz.
- **Calibration:** Ein Subtest ist nur grün, wenn der Check die Fälschung als Violation erkennt. Eine nicht erkannte Calibration lässt den Test fehlschlagen.
- **Reach:** Constructed Histories laufen mit aktiven Probes. Ein nicht betretener deklarierter State lässt den Test fehlschlagen.
- **Violation:** rapid shrinkt die History. Ausgegeben werden die minimale History, Expected, Trace, Diff und eine **Replay-Zeile**:
  `go test ./internal/orders -run 'TestOracle/orders.cancel-is-final/random' -rapid.seed=123456 -rapid.failfile=…`
- **Strukturierte Marker:** Jede Violation schreibt zusätzlich `ORACLE_VIOLATION {"id":…,"checkpoint":…}` ins Test-Log. Der Gap-Check zählt nur solche Kills (siehe 6).
- **Determinismus:** Feste Seeds laufen im Gap-Check-Baseline zweimal. Nichtdeterministische Tests werden markiert und judgen nicht.

---

## 5. HTTP-Routes testen (`httporacle`)

### 5.1 Ziel-Modi

| Modus | Ziel | Gap-Check | Probes | Einsatz |
|---|---|---|---|---|
| **In-Process** (Default) | `http.Handler` via `httptest` | ✅ | ✅ | Normalfall, schnell |
| **Black-Box** | Base-URL eines laufenden Servers | ❌ | ❌ | Staging, Nicht-Go-Services, Smoke |

### 5.2 Kernproblem: serverseitig erzeugte Werte

IDs, Timestamps und ETags kann das Modell nicht vorhersagen, und es darf sie nicht aus dem Prod-Output lesen. Lösung:

- **Symbolic References:** Der Plan referenziert Ressourcen symbolisch (`$order1`). Der Driver mappt `$order1 → <echte ID>` und normalisiert die Observations zurück auf symbolische Namen. Das Modell arbeitet nur mit Symbolen.
- **Maskierung:** Felder wie `created_at`, `etag` und `request_id` werden pro Route deklarativ maskiert oder nur auf Format/Monotonie geprüft (Constraint statt Wert).
- **Allowed Sets:** Listen ohne garantierte Sortierung werden als Multiset verglichen, mit Sortierung als Sequenz.

### 5.3 API (Entwurf)

```go
package httporacle

type Client struct {
	Handler http.Handler // In-Process
	BaseURL string       // Black-Box (alternativ)
	Refs    *Refs        // Symbolic-ID-Mapping pro History
	Mask    map[string][]string // Route-Pattern → JSON-Pointer zu maskieren
	Headers []string            // beobachtete Header (Rest ignoriert)
}

type Request struct {
	Method, Path string // Path darf Symbole enthalten: "/orders/$order1/cancel"
	Body     any
	As       string // Auth-Kontext (Rolle/User-Symbol)
	BindRef  string // "$order1": ID aus Response an Symbol binden (JSON-Pointer via BindFrom)
	BindFrom string // "/id"
}

// Observation: {"status":409,"body":{…normalisiert…},"headers":{…}}
func (c *Client) Do(ctx context.Context, rec *oracle.Recorder, checkpoint string, r Request)
```

### 5.4 Zustandsisolation pro History

Jede History braucht einen frischen Zustand, sonst gibt es Flakiness und unbrauchbares Shrinking.

| Strategie | Geschwindigkeit | Wann |
|---|---|---|
| In-Memory-Repo / Fake | sehr schnell | Domain-Logik ohne SQL-Semantik |
| Postgres-Transaktion + Rollback | schnell | Handler nutzen injizierbare `pgx.Tx` |
| Postgres `CREATE DATABASE … TEMPLATE` | mittel (~50–200 ms) | echte SQL-Semantik, Migrations, Constraints |
| testcontainers pro Test-Package | langsam | nur als Basis für Template-DB |

Default: **Template-DB pro History**, ein Container pro Package. Das ist eine Annahme und vor P1 zu messen.

### 5.5 Beispiel-Oracle: Order-Lifecycle

```go
// Law: Für jede Folge von Create/Get/Pay/Cancel gilt:
// Eine stornierte Order bleibt storniert; ein zweiter Cancel liefert 409;
// GET liefert immer den Status des letzten erfolgreichen Übergangs;
// fremde User erhalten 404 (nicht 403), um Existenz nicht zu verraten.
// Limits: keine Aussage zu Nebenläufigkeit, Pagination, Webhooks.

type Op struct {
	Kind  string // create|get|pay|cancel
	Order string // "$o1".."$o3"
	As    string // "alice"|"bob"
}

type Plan struct{ Ops []Op }

// Modell: kleine Simulation, keine Imports aus internal/orders.
type modelOrder struct {
	Owner  string
	Status string // open|paid|cancelled
}

func model(p Plan) []oracleObs {
	orders := map[string]*modelOrder{}
	var out []oracleObs
	for i, op := range p.Ops {
		cp := fmt.Sprintf("op[%d] %s", i, op.Kind)
		o, ok := orders[op.Order]
		visible := ok && o.Owner == op.As
		switch op.Kind {
		case "create":
			if ok { out = append(out, obs(cp, 422)); continue } // Symbol bereits belegt → Plan-Regel
			orders[op.Order] = &modelOrder{Owner: op.As, Status: "open"}
			out = append(out, obsBody(cp, 201, "open"))
		case "get":
			if !visible { out = append(out, obs(cp, 404)); continue }
			out = append(out, obsBody(cp, 200, o.Status))
		case "pay":
			switch {
			case !visible:            out = append(out, obs(cp, 404))
			case o.Status != "open":  out = append(out, obs(cp, 409))
			default: o.Status = "paid"; out = append(out, obsBody(cp, 200, "paid"))
			}
		case "cancel":
			switch {
			case !visible:                  out = append(out, obs(cp, 404))
			case o.Status == "cancelled":   out = append(out, obs(cp, 409))
			default: o.Status = "cancelled"; out = append(out, obsBody(cp, 200, "cancelled"))
			}
		}
	}
	return out
}

func TestOracle(t *testing.T) {
	oracle.Run(t, oracle.Property[Plan, Plan, []oracleObs]{
		ID: "orders.lifecycle",
		Law: oracle.Law{
			Statement: "Für jede Op-Folge entspricht jede Response dem Lifecycle open→paid|cancelled; cancelled ist final; fremde Orders sind 404.",
			Authority: "docs/api/orders.md#lifecycle; Entscheidung 404-statt-403 @maxm 2026-11-02",
			Limits:    []string{"keine Nebenläufigkeit", "keine Pagination", "keine Webhooks"},
			Status:    oracle.Adopted,
		},
		Owns: []string{"example.com/app/internal/orders", "example.com/app/internal/api/orderhandlers"},
		Histories: oracle.Histories[Plan]{
			Generated: genPlan(), // rapid: 1–30 Ops, 3 Symbole, 2 User
			Seeds:     []uint64{1, 2, 3},
			Constructed: map[string]oracle.Constructed[Plan]{
				"double-cancel": {History: planOf("create $o1 alice", "cancel $o1 alice", "cancel $o1 alice"),
					Enters: []string{"orders.cancel.already-cancelled"}},
			},
		},
		Model: model,
		Driver: func(ctx context.Context, p Plan, rec *oracle.Recorder) {
			app := newTestApp(t) // frische Template-DB + Handler
			c := httporacle.Client{Handler: app.Handler, Refs: httporacle.NewRefs(),
				Mask: map[string][]string{"*": {"/created_at", "/updated_at"}}}
			for i, op := range p.Ops {
				c.Do(ctx, rec, fmt.Sprintf("op[%d] %s", i, op.Kind), toRequest(op))
			}
		},
		Check: func(p Plan, want []oracleObs, tr oracle.Trace) oracle.Verdict {
			return oracle.DiffTrace(want, tr) // erster abweichender Checkpoint
		},
		States: []string{"orders.cancel.already-cancelled"},
		Calibrations: []oracle.Calibration[Plan]{{
			Name: "zweiter Cancel liefert 200", Law: "orders.lifecycle", History: "double-cancel",
			Corrupt: oracle.SetStatusAt("op[2] cancel", 200),
		}},
	})
}
```

---

## 6. Gap-Check (`oracle-gaps`)

Der Gap-Check ist der eigentliche Mehrwert gegenüber rapid und gremlins.

```sh
oracle-gaps ./internal/orders/... --seed 1 --out .oracle-gaps/
```

### Ablauf

1. **Discovery:** Oracle-Tests finden (Dateien `*_oracle_test.go`, Aufrufe von `oracle.Run`) und `Owns` auflösen (`go/packages`, SSA für Funktions-Owns).
2. **Baseline:** `go test -json` mit festen Seeds, zweimal. Ergebnis pro Test: pass, failing law (judgt nicht), nondeterministisch (judgt nicht) oder broken (Datei lädt nicht).
3. **Coverage-Mapping:** `-coverprofile` pro Test, damit pro Mutant nur Tests laufen, die die Zeile erreichen.
4. **Mutanten erzeugen** (`go/ast`, nur Owned Code, ohne Probe-Code):
   - Vergleichsoperatoren (`<`→`<=`, `==`→`!=`), Bedingung negieren, `if`-Zweige tauschen
   - Arithmetik (`+`→`-`, `±1`), Konstanten
   - Statement oder Call entfernen (inkl. `tx.Commit()`, Cache-Invalidierung, Event-Publish)
   - Return durch Zero-Values ersetzen; `return err` → `return nil`
   - HTTP-spezifisch: Statuscode-Konstanten tauschen (`StatusConflict`→`StatusOK`), Auth-/Ownership-Check entfernen
5. **Ausführung:**
   - v1: `go test -overlay mutant.json`, keine Repo-Kopie und parallelisierbar. Kosten: ein Compile pro Mutant.
   - v2: **Mutant Schemata**, also alle Mutanten in ein Binary kompilieren und per Env-Var (`ORACLE_MUTANT=17`) schalten. Das ist um Größenordnungen schneller und wird für größere Pakete nötig.
6. **Klassifikation pro Mutant:**
   - `killed`: Mindestens ein `ORACLE_VIOLATION`-Marker einer registrierten Property. Eine normale Testfailure ist ein **unregistered kill** und zählt nicht.
   - `survivor`: Gap.
   - `blocked`: nur von failing laws oder broken Files erreicht; der Report ist dann provisorisch.
   - `crashed`, `timeout`, `extra-work`: Laufzeit oder Allocs über `Bounds.WorkRatio` (Default 1.1×).
   - `unowned`: Code ohne Oracle, nur als Warnung.
7. **Report:** `summary.md` (pro Survivor Diff, Ort und eine Handlungsanweisung: fehlende History, Observation oder Law), `results.json`, Logs.
   Exit 0 heißt nur „Lauf vollständig", Gaps können trotzdem offen sein. Mit `--fail-on-gaps` wird das CI-tauglich.

---

## 7. Reach & Probes

```go
// Produktionscode
if o.Status == StatusCancelled {
	probe.Hit("orders.cancel.already-cancelled")
	return ErrConflict
}
```

- `probe.Hit` ist ohne Build-Tag `oracleprobe` eine leere, inline-bare Funktion. Der Compiler eliminiert sie, es entsteht kein Prod-Overhead.
- `oracle.Run` setzt den Tag für Constructed Histories über `go test -tags oracleprobe`, das ist Teil des Makefile- oder CI-Targets.
- Der Gap-Check mutiert Probe-Statements nicht.
- `oraclelint` prüft, dass jeder `States`-Name einen `probe.Hit` im Owned Code hat und umgekehrt.

---

## 8. `oraclelint` (go/analysis)

Hier kann Go mehr erzwingen als die TS-Version, in der die Unabhängigkeit des Modells nur per Review geprüft wird.

| Regel | Prüfung |
|---|---|
| ORC-002 Unabhängigkeit | Das Modell liegt in eigenem Paket (`…/oraclemodel`) oder einer Datei mit Präfix `model_`. Es darf **keine** `Owns`-Pakete importieren, transitiv geprüft. |
| ORC-001 Pflichtfelder | `Law.Statement`, `Law.Authority`, `Law.Limits` sind nicht leer; `ID` ist eindeutig im Modul. |
| Driver-Reinheit | Der Driver ruft keine `Check`- oder Model-Funktionen auf. |
| Observations = Daten | Zur Compilezeit nur Warnung bei Pointer-/Interface-Typen, harte Prüfung zur Laufzeit im Recorder. |
| Literate Oracle | Vor `oracle.Run` steht ein Kommentarblock mit Law und Limits, und er wird bei Änderungen am Law mitgeändert (Heuristik: Diff-Check im CI). |
| Probe-Konsistenz | siehe 7 |

---

## 9. Agent-Workflow (Skills)

Port des `oracles-explore`-Workflows als `skills/go-oracles/SKILL.md`:

1. **Explore:** Kandidaten für Routes und Services mit Zustand finden, Gap-Check ohne Oracles laufen lassen und `unowned` als Landkarte nutzen.
2. **Probe:** kleine Skripte gegen die echte API (`httptest`), um Constraints, Dynamik und Grenzen zu finden.
3. **Potential Oracle:** Der Agent schlägt Laws als „Für jede …"-Sätze vor, mit Authority-Kandidaten, Rivals und offenen Fragen. **Der Mensch setzt `adopted`.**
4. **Write:** Oracle-Datei mit Modell, Driver, Check, Constructed Histories für jede Boundary sowie mindestens einer Calibration pro Law.
5. **Gap-Loop:** `oracle-gaps` ausführen, Survivors durch zusätzliche Histories, Observations oder Laws schließen. Exits sind verboten; Designfragen gehen an den Menschen.
6. **Review:** Checkliste (ORC-IDs übernommen, siehe TanStack `oracle-checklist.md`).

Regel für Agents: **Erwartungen nie an Prod-Output anpassen.** Bei einer Violation den RED-Zustand zeigen, dann ist entweder Prod falsch oder das Law ist `open` und geht an den Menschen.

---

## 10. Phasenplan

Aufwand als Einschätzung, Umsetzung mit Agent und einem Entwickler im Review.

| Phase | Inhalt | Aufwand | Exit-Kriterium |
|---|---|---|---|
| **P0 Core** | `oracle.Property`, `Run`, Recorder, Verdict, Replay, Calibration (Corrupt), Fixed/Seeds/Generated | 3–5 Tage | Order-Beispiel in-memory grün, Calibration erkannt, Shrinking liefert minimale History |
| **P1 HTTP** | `httporacle` (Refs, Mask, Allowed Sets), Template-DB-Helper, Constructed Histories | 4–6 Tage | 1 echte Route-Gruppe im Projekt abgedeckt, < 30 s für 200 Histories |
| **P2 Gap-Check** | Discovery, Baseline, Coverage-Mapping, AST-Mutanten, Overlay-Runner, Klassifikation, Report | 2–3 Wochen | Survivors der Route-Gruppe gelistet und mindestens 1 echter Bug oder Lücke gefunden |
| **P3 Härtung** | Probes/Reach, `oraclelint`, Skill, Mutant Schemata | 1–2 Wochen | Lint im CI, Agent schließt Gaps ohne Hilfe |
| **P4 optional** | Concurrent Histories + Linearizability (porcupine), Black-Box-Modus | 1–2 Wochen | Race-Bug in Idempotenz/Payment reproduzierbar |

**MVP mit Nutzwert ist P0 + P1** (ca. 2 Wochen). Bis dahin entspricht der Ansatz methodisch „rapid mit Disziplin". Ab P2 entsteht der echte Unterschied.

---

## 11. Risiken

| Risiko | Wirkung | Gegenmaßnahme |
|---|---|---|
| Modell baut Prod nach (Agent kopiert Logik) | Oracle bestätigt nur Bugs | `oraclelint`-Importregel, Calibrations Pflicht, Review der Modelle |
| Gap-Check zu langsam (Compile pro Mutant) | wird nicht genutzt | Coverage-Filter, Schemata (P3), nur geänderte Owns im PR-Lauf |
| DB-Isolation langsam/flaky | Shrinking unbrauchbar | Template-DB messen; Repo-Fakes für reine Logik |
| Survivor-Flut bei großem `Owns` | Frust | Owns klein schneiden (pro Route-Gruppe), inkrementell |
| Laws ohne echte Authority | Tests zementieren Zufallsverhalten | `observed`/`open` werden nicht ausgeführt; Authority-Pflichtfeld |
| Upstream-Divergenz zu TanStack | doppelte Arbeit, falls offizieller Go-Port kommt | Begriffe und ORC-IDs 1:1 übernehmen; früh Kontakt zum Upstream (Roadmap sucht Sprach-Contributors) |

---

## 12. Offene Entscheidungen

1. **Eigenes Repo vs. Upstream-Beitrag:** TanStack Oracles ist MIT-lizenziert, und die Roadmap nennt andere Sprachen als Top Priority. Empfehlung: P0/P1 intern bauen und danach im Upstream-Discord oder als Issue einen Go-Port vorschlagen.
2. **Default-Isolation:** Template-DB oder Tx-Rollback hängt davon ab, ob Handler eine injizierbare Tx unterstützen. Vor P1 messen.
3. **Mutationsausführung:** Overlay (einfach) zuerst, Schemata erst bei Bedarf.
4. **rapid State Machine vs. eigener Plan-Typ:** Empfehlung ist der eigene Plan-Typ (`[]Op`) mit rapid-Generator, weil Plan und Modell so explizit und replaybar bleiben; `rapid.StateMachine` versteckt den Plan.
5. **Pilot-Route-Gruppe:** am besten die mit dem meisten Zustand und Geldbezug (Billing/Subscriptions o. ä.).

---

## Quellen

- TanStack Oracles: https://tanstack.com/oracles/latest · https://github.com/TanStack/oracles (Glossar, `oracle-checklist.md`, `reference/gap-check-and-replay.md`)
- Blog: https://tanstack.com/blog/introducing-tanstack-oracles
- rapid: https://github.com/flyingmutant/rapid · porcupine: https://github.com/anishathalye/porcupine · gremlins: https://github.com/go-gremlins/gremlins
