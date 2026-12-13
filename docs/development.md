# Development

```sh
make build        # compile
make test         # unit tests, no Home Assistant needed
make testacc      # both live suites on the container and on Home Assistant OS, all four at once
make lint         # golangci-lint
make check-all    # everything CI runs
```

The live suites need Docker, curl and python3, and QEMU for Home Assistant OS (`brew install qemu`).

## The test server

`.scripts/testenv.sh up` starts Home Assistant 2026.12.1 in Docker with an MQTT broker, a pretend ESPHome plug and a pretend Zigbee radio beside it, answers the questions a new install asks, makes a token and prints the environment the suites read. Ports are open on 127.0.0.1 only.

`.scripts/haosenv.sh up` does the same in Home Assistant OS 18.4, in a QEMU machine. Its first run downloads the OS and installs Home Assistant, a few minutes; later runs start from that disk in under a minute. `make testacc-haos-sdk` and `make testacc-haos-tools` run one suite on it.

The machine reaches only the broker, so it never finds the devices on your network. Reads that fetch from the internet are skipped there; the container suites cover them.

It also reaches a small registry beside it, over its SSH link, holding a pretend app the apps journey installs, runs and removes, and the File editor app the file journey uses, built from its source on the first run. The tests that install apps or restore backups tell the Supervisor not to mind the missing internet while they run.

```sh
eval "$(make testenv-up)"
make test-tools
make testenv-down
```

It loads Home Assistant's own pretend devices, the `demo` and `kitchen_sink` integrations: about 80 devices, 130 entities and a handful of repairs.

Never point the suites at a Home Assistant you care about. They write to it.

## Pretend devices

Each suite sets MQTT up against the broker and announces three devices of its own before its tests, so the audits have something they are known to find:

| Device | What is wrong with it |
|---|---|
| Suite Door Sensor | battery at 7% |
| Suite Plug | cannot be reached |
| Suite Thermometer | nothing |

On the container, each suite also sets up the pretend ESPHome plug, with its encryption key, as a real one is. ESPHome builds it to run as a program. Home Assistant OS has none.

It sets ZHA up on the pretend Zigbee radio too (`.scripts/pretend-radio.py`), and lets its three devices join: a plug heard well, a sensor heard weakly, and a remote that goes quiet a few minutes later. ZHA is told to wait only a minute before it counts a device as gone.

A test changes what one says and puts it back:

```go
devices := testenv.Pretending(ha)
devices.Say(ctx, testenv.Door, "battery", "3")
devices.Reach(ctx, testenv.Plug, true)
```

They are announced through Home Assistant's own `mqtt.publish`, so no MQTT library is needed. `lib/testenv/pretend.go` has the rest: `Announce` a device of a test's own, `Forget` it after.

## The suites

| Where | What |
|---|---|
| `tools/`, `cli/`, `sdk/homeassistantws/` | unit tests against a stand-in (`sdk/homeassistanttest`) |
| `acceptance/homeassistant` | the client against a real Home Assistant |
| `acceptance/tools` | every tool, and the built binary, against a real Home Assistant |

The tool suite fails when a registered tool was never called, and when any answer contains the token.

## Adding a tool

1. Add it in `tools/`, and to one toolset in `tools/all_tools.go`.
2. Unit test it against the stand-in in `tools/`.
3. Test it live in `acceptance/tools`.
4. Add it to `docs/tools.md`.

A tool that changes something is added as a write tool with hints, takes `dry_run`, and reads back what it changed.

## Rules

See [CONTRIBUTING.md](../CONTRIBUTING.md). In short: no AI attribution, plain short English, tests against a real server.
