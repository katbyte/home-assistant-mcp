# The Go client

Home Assistant publishes no complete description of its API. Its documentation names 16 socket commands; its source defines 629, and 163 web addresses beside them. So both clients are generated from the source.

## Using it

```go
conn, _ := homeassistantws.New("https://homeassistant.local:8123", token)
ha, _ := homeassistantclient.New(conn)

entities, err := ha.ConfigEntityRegistry.List(ctx)   // config/entity_registry/list
states, err := ha.Core.GetStates(ctx)                // get_states
```

Each group of commands is a field on the client. A command with no group, like `get_states`, is under `Core`. Every type is `homeassistant.Something`.

What the types keep apart:

- **Records.** A record several commands answer is one type: `Device`, `Area`, `Floor`, `Label`, `EntityEntry`, `ConfigEntry`, `State`, and each helper (`Counter`, `Zone`, `Timer`). They are named in `workarounds.go`.
- **Fixed words.** A field that holds one of a few words is an enum with constants: `ConfigEntryStateSetupError`, `IssueSeverityCritical`.
- **Ids.** `EntityID`, `DeviceID`, `AreaID`, `FloorID`, `LabelID`, `ConfigEntryID` and `UserID` are types of their own, so a device's id cannot go where an entity's is wanted. Other ids stay text.
- **Dates.** A date is a `homeassistant.Time`, and one counted in seconds a `UnixFloat`. One in a form not known reads as no date, with its text kept in `Unread`.
- **Clearing.** A field that may be sent as null is a `client.Nullable`: `client.Null[T]()` clears it, `client.NullableOf(v)` sets it, and left alone it is not sent.
- **Zero and nothing.** A number whose 0 means something is a pointer: level 0 is the ground floor, no level is not.

`homeassistant.Operations` lists every command and whether it only reads. `homeassistantws.ReadsOnly(homeassistant.IsRead)` makes a connection refuse the rest unsent; the MCP server uses it unless started with `--enable-write`.

## How it is made

```sh
make spec SOURCE=../core   # read a checkout of the release, write both documents into api-defs/
make generate              # pandorest turns them into definitions and the two clients
```

`make spec` reads every command and every web address the source declares: its name, its fields, which are required, and who may call it. It fails and lists whatever it could not read, so nothing is dropped quietly.

[pandorest](https://github.com/katbyte/pandorest) does the rest. What it is told beyond the documents is in `sdk/pandorest/workarounds`: the kinds of id, how dates are written, and which commands only read. `make gencheck` fails when the generated code is stale, and `make apicheck` when a command has no method.

## Which commands only read

Home Assistant has no read-only role, so the 226 commands that change nothing are named by hand in `reads.go`, each checked against the source. Every other command counts as a change, including one a new release adds, until someone lists it.

Left out on purpose: subscriptions, reads that make Home Assistant call outside the home, commands that hand out a token, the debug console, and `supervisor/api`.

## Answers

The source says what a command takes and never what it answers. So the live suites note the shape of every answer they hear, and `make generate` types the answers from that, with the rules in `sdk/pandorest/workarounds/answers.go`:

```sh
make answers               # run all four live suites, noting shapes into api-defs/*-answers-<release>.json
make generate
```

Only the shape is kept, never the data. 212 commands and 100 web addresses answer a typed record so far; the rest answer raw JSON. One gets typed by a live test calling it.

A field only ever seen as null is `any` until a test sets it. What each integration keeps of its own (an entity's options and capabilities) is never typed.

## How it is tested

Against a real Home Assistant, in `acceptance/homeassistant`. A sweep calls all 226 reads through the generated client; each must answer something that fits its type with nothing lost, or have a case in `sweep_cases_test.go` saying why not. On the test home 122 answer, 29 answer nothing, 72 are refused (57 belong to integrations it does not run) and 3 are skipped.

Other tests write: the registries, one item in every kept list, a field set and cleared again, a state change heard, a device announced over MQTT and taken back.

## The web API

Setting an integration up, the automation, script and scene files, logging in, uploads and downloads do not go over the socket. They are plain web addresses, and `sdk/homeassistantweb` has a method for each: 194 verbs at 163 addresses.

```go
api, _ := homeassistantwebclient.New("https://homeassistant.local:8123", token)

entries, err := api.Config.GetConfigConfigEntriesEntry(ctx)        // GET /api/config/config_entries/entry
flow, err := api.Config.PostConfigConfigEntriesFlow(ctx, body)     // POST /api/config/config_entries/flow
log, err := api.ErrorLog.GetErrorLog(ctx)                          // GET /api/error_log
```

A method is named after its verb and address, and grouped by the address's first part. One with a single option takes it as an argument. An answer that is not JSON (a log, a backup, a picture) is the response itself, to read and close. A refusal carries what Home Assistant said.

Left out, by name in `sdk/pandorest/views.go`: three views with an address per thing a home sets up, which the source cannot list, and the pretend Hue bridge, which is a server of its own.

Tested live in `acceptance/homeassistant/web_*_test.go`. The sweep calls all 106 GETs: 53 answer, 1 answers nothing, 50 are refused (35 belong to integrations the test home does not run), 2 are skipped. Other tests set up and remove a helper, walk a repair, log in, write the automation, script and scene files, send files and a backup, and open an app's page. A whole run fails unless each of the 194 was called or is excused by name in `web_coverage_test.go`.

## The connection

`sdk/homeassistantws` logs in with a long-lived access token, numbers each message, matches answers to calls, and dials again after the connection is lost. A refused command is a `*client.CallError` with Home Assistant's code in `ErrName`.

```go
sub, err := conn.Subscribe(ctx, "subscribe_events", map[string]any{"event_type": "state_changed"}, func(event json.RawMessage) { ... })
defer sub.Close(ctx)
```

`Subscribe` is for the commands that send events. Events are handed over one at a time, in order. A subscription ends when closed or when its connection goes away (`sub.Err()` says which); subscribe again to carry on. The generated methods for these commands only send the command, so use `Subscribe`.

`KeepAlive(every)` pings Home Assistant and closes a connection whose ping goes unanswered, so a hung server is noticed in seconds.

## Known gaps

- A helper's `update` replaces the whole item: send every field it was made with, not only the one to change.
- A device trigger, condition or action carries keys of its integration's own, which the typed record drops. Three reads are skipped for it.
- `GET /auth/login_flow/{flow_id}` answers 500. That is a bug in Home Assistant.
- A web body the source does not describe (a flow's answers, a file's content) is raw JSON.
- An optional number is left out when 0, unless it is one of the few named in `workarounds.go` whose 0 means something (an elevation, a number that starts at 0).
- A read-only connection refuses every subscription, since none is listed as a read.
- A schedule's days are not in its typed record.
- An entity's alias that stands for its own name comes as null and reads as an empty alias. Sent back that way, Home Assistant drops it.
- 43 fields are untyped because the source checks them with something `make spec` does not read yet.

## Moving to a new release

Check out the release, run `make spec` and `make generate`, set the image in `.scripts/testenv.sh`, then `make answers` and generate once more. New commands are changes until listed in `reads.go`; the sweep then says what each new read needs.
