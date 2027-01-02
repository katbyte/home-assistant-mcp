# home-assistant-mcp - a Home Assistant MCP server, CLI and Go SDK

[![GitHub release](https://img.shields.io/github/v/release/katbyte/home-assistant-mcp?color=blueviolet)](https://github.com/katbyte/home-assistant-mcp/releases/latest)
[![Go Version](https://img.shields.io/github/go-mod/go-version/katbyte/home-assistant-mcp?color=00ADD8)](https://github.com/katbyte/home-assistant-mcp/blob/main/go.mod)
![build](https://github.com/katbyte/home-assistant-mcp/actions/workflows/build.yaml/badge.svg)
![tests](https://github.com/katbyte/home-assistant-mcp/actions/workflows/pr-acceptance.yaml/badge.svg)
![lint](https://github.com/katbyte/home-assistant-mcp/actions/workflows/pr-golangci-lint.yaml/badge.svg)
[![coverage](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/katbyte/home-assistant-mcp/badges/coverage.json)](https://github.com/katbyte/home-assistant-mcp/actions/workflows/coverage.yaml)

An MCP server for looking after a Home Assistant from an AI client such as Claude Code. It is for checking and administering a home first: what is set up, what is broken, what is unreachable, what is running low. With writes on, it also makes, fixes and runs automations, scripts and scenes, names, moves and tidies devices and entities, lays out areas, floors, labels, zones and categories, adds and sets up integrations, makes helpers, builds dashboards, keeps to-do lists and calendars, fixes statistics, sets up the energy dashboard, installs and runs apps, installs updates, makes and restores backups, restarts Home Assistant, and runs any action it is asked to. With `--undo` as well, most changes can be put back.

It only reads unless told otherwise. Every tool is tested against a real Home Assistant.

Built for Home Assistant 2026.12.1. `server_info` says so when the one it reaches runs another release.

## Install

```sh
go install github.com/katbyte/home-assistant-mcp@latest
```

Every release is signed with cosign and carries a record of how it was built. To check a download, or the image:

```sh
gh attestation verify home-assistant-mcp_*_linux_amd64.tar.gz --repo katbyte/home-assistant-mcp
gh attestation verify oci://ghcr.io/katbyte/home-assistant-mcp:latest --repo katbyte/home-assistant-mcp
```

## Quick start

Make a long-lived access token in Home Assistant: your profile, Security, Long-lived access tokens. Put it and the address in `~/.home-assistant-mcp`:

```sh
SERVER=https://homeassistant.local:8123
TOKEN=<the token>
```

A plain `http://` address is refused unless it is this machine, as the token would cross the network readable. For a Home Assistant reached no other way, add `ALLOW_HTTP_FOR=` and its address, or `ALLOW_HTTP=true` for any.

Check it connects, then register it with your client:

```sh
home-assistant-mcp info
claude mcp add home-assistant -- home-assistant-mcp serve
```

Use an administrator's token. Home Assistant refuses other users most of what these tools ask, and it has no read-only token, so reading only is this server's job: see below.

## What is here

| | |
|---|---|
| `sdk/homeassistant` | a typed client with a method for every command Home Assistant takes over its socket, generated from its source |
| `sdk/homeassistantws` | the socket connection that client calls through |
| `sdk/homeassistantweb` | a typed client with a method for every address of its web API |
| `sdk/homeassistanttest` | a stand-in Home Assistant for tests |
| `tools` | the MCP tools, and which of them a session gets |
| `home-assistant-mcp serve` | the MCP server, over stdio or HTTP |
| `home-assistant-mcp tools` | lists the tools the flags would load, with no server |
| `home-assistant-mcp info` | checks the address and the token, and says which release it reaches |

## Toolsets

A session loads `core` and `audit` unless `--toolsets` names others, or `all`, which leaves out running actions and restoring backups: `--toolsets all,actions,backups` adds them. It only reads until `--enable-write` is given, and deletes nothing until `--enable-delete` is given as well. [docs/tools.md](docs/tools.md) lists every tool.

| Toolset | Tools | For |
|---|---|---|
| `core` | 10 | which Home Assistant this is, its integrations, devices, entities and areas, the repairs it has raised and the errors it has logged, and with writes on undoing a change |
| `audit` | 17 | finding what is wrong; each only reports |
| `automations` | 22 | automations, scripts, scenes and blueprints: read them, trace their runs, check them, and with writes on make, fix, run and remove them |
| `devices` | 6 | find what uses an entity, and with writes on, name, move, label, enable and disable devices and entities, give them icons, and remove what is left behind |
| `areas` | 19 | areas, floors, labels, zones and categories: list them, and with writes on make, change and remove them |
| `integrations` | 9 | what was found to set up and what one gives for debugging, and with writes on add integrations by answering their questions, change their options, and enable, reload, ignore and remove them |
| `helpers` | 4 | the toggles, numbers, dropdowns, counters, timers, schedules and other helpers, and with writes on make, change and remove them |
| `dashboards` | 10 | dashboards and their cards: read them, and with writes on make, change and remove them, a view or a card at a time |
| `todos` | 6 | the to-do lists and their items, and with writes on add, change, tick off, move and remove items |
| `calendars` | 5 | the calendars and their events, and with writes on make, change and remove events |
| `statistics` | 5 | the long-term statistics, and with writes on fix their units and sums, write past hours in or remove them |
| `energy` | 2 | the energy dashboard's settings, and with writes on set it up |
| `marketplace` | 6 | what the Marketplace offers and has installed, and with writes on install, update and remove it |
| `esphome` | 1 | the ESPHome devices: online or not, their firmware, updates waiting, and encryption |
| `zigbee` | 12 | the Zigbee network ZHA runs: its radio and channel, how well each device is heard, what it goes through and its settings; pairing, removing, setting up again and binding devices, backups, and how long before a device counts as gone |
| `machine` | 3 | the Home Assistant OS machine: its disk, network and storage, and with writes on rename it, set its addresses and restart it |
| `apps` | 8 | the apps Home Assistant OS runs, once called add-ons: read them and their logs, and with writes on install, set up, start, stop and remove them |
| `server` | 11 | check the configuration, read its web server's settings and its YAML files, and with writes on change those files, reload or restart, change the home's settings, turn on debug logging, install or skip updates and ignore repairs |
| `backups` | 3 | the backups, and with writes on make one; restoring one needs deletes on, and `all` does not bring it |
| `actions` | 2 | the actions there are, and with writes on run one, such as turning a light on; `all` does not bring that |

## Audits

`audit_all` runs them all and is the place to start.

| Audit | Finds |
|---|---|
| `audit_integrations` | integrations that failed to set up, are still retrying, or are disabled |
| `audit_repairs` | every repair Home Assistant has raised and nobody ignored |
| `audit_entities` | entities that are unavailable, unknown, or left behind with nothing providing them |
| `audit_devices` | devices that are unreachable, have no entities, are disabled, or are in no area |
| `audit_batteries` | batteries under 20 percent, or under the level you give |
| `audit_updates` | updates that are waiting |
| `audit_esphome` | ESPHome devices offline, unencrypted, behind, or missing from the ESPHome app |
| `audit_zigbee` | Zigbee devices gone quiet or heard weakly, and old radios left behind |
| `audit_machine` | the Home Assistant OS machine's disk filling or worn, no internet, its clock, or weak Wi-Fi |
| `audit_automations` | automations that did not load, are turned off, or never ran |
| `audit_references` | automations, scripts, scenes and dashboards that name an entity that is gone |
| `audit_backups` | no backup, an old one, or one that failed |
| `audit_names` | devices with no name, and names with stray spaces |
| `audit_statistics` | statistics Home Assistant stopped keeping or cannot keep |
| `audit_energy` | what the energy dashboard cannot use, a device counted twice, and a plug plugged into another |
| `audit_categories` | empty categories, and things in none |

An audit reports and leaves the judgement to whoever asked. [docs/audits.md](docs/audits.md) says what each check means.

## Settings

Each is a flag, an environment variable, or a line in `~/.home-assistant-mcp`, or in the one file `--config` names in its place. A name in the file that is no setting stops the start.

| Flag | Environment | What it does |
|---|---|---|
| `--server` | `HOME_ASSISTANT_SERVER` | the address, as a browser takes it |
| `--token` | `HOME_ASSISTANT_TOKEN` | the long-lived access token |
| `--allow-http` | `HOME_ASSISTANT_ALLOW_HTTP` | allow a Home Assistant over plain `http://`, which sends the token where anyone on the way can read it; one on this machine needs nothing |
| `--allow-http-for` | `HOME_ASSISTANT_ALLOW_HTTP_FOR` | allow plain `http://` for these addresses alone, each a url or a host and port |
| `--enable-write` | `HOME_ASSISTANT_ENABLE_WRITE` | register tools that change something |
| `--enable-delete` | `HOME_ASSISTANT_ENABLE_DELETE` | register tools that delete; needs `--enable-write` |
| `--ask` | `HOME_ASSISTANT_ASK` | ask the person at the client before each change or delete those two load; needs `--enable-write` |
| `--toolsets` | `HOME_ASSISTANT_TOOLSETS` | which groups to load: `all`, `core`, `audit`, `automations`, `devices`, `areas`, `integrations`, `helpers`, `dashboards`, `todos`, `calendars`, `statistics`, `energy`, `marketplace`, `esphome`, `zigbee`, `apps`, `machine`, `server`, `backups`, `actions`, or a family such as `script` |
| `--allow-tools` | `HOME_ASSISTANT_ALLOW_TOOLS` | tools to add by name or pattern |
| `--deny-tools` | `HOME_ASSISTANT_DENY_TOOLS` | tools to leave out |
| `--undo` | `HOME_ASSISTANT_UNDO` | keep what each change changes in a file, which `undo` puts back; needs `--enable-write` |
| `--undo-dir` | `HOME_ASSISTANT_UNDO_DIR` | where those files go, `~/.local/state/home-assistant-mcp/undos` by default |
| `--time-zone` | `HOME_ASSISTANT_TIME_ZONE` | the zone answers give their times in, such as `UTC`; the home's own by default |
| `--listen` | `HOME_ASSISTANT_LISTEN` | serve over HTTP at this address in place of stdio |
| `--auth-token` | `HOME_ASSISTANT_AUTH_TOKEN` | the bearer token HTTP clients must send |
| `--allow-no-auth` | `HOME_ASSISTANT_ALLOW_NO_AUTH` | serve HTTP with no token, so anyone who can reach the port can use every tool |
| `--config` | `HOME_ASSISTANT_CONFIG` | read settings from this file and not `~/.home-assistant-mcp` |
| `--log` | `HOME_ASSISTANT_LOG` | how much to log: `info`, `debug` or `trace`; warnings and errors alone by default |

Without `--enable-write` the connections themselves also refuse every command that changes something, whatever tool asked. Every tool that changes something takes `dry_run`.

## Use it from Go

`sdk/homeassistant` has a method for every one of the 629 commands Home Assistant takes over its socket. `sdk/homeassistantws` is the connection it calls through. `sdk/homeassistantweb` has one for each of the 194 verbs of its web API.

```go
conn, _ := homeassistantws.New("https://homeassistant.local:8123", token, homeassistantws.ReadsOnly(homeassistant.IsRead))
defer conn.Close()

ha, _ := homeassistantclient.New(conn)
devices, err := ha.ConfigDeviceRegistry.List(ctx)
```

`ReadsOnly` makes the connection refuse any command that changes something. Leave it out to write.

[docs/sdk.md](docs/sdk.md) says how both are generated and how far they are typed.

## How this is built

- I set the design, the scope and the rules, and decide what stays.
- Both clients are generated with [pandorest](https://github.com/katbyte/pandorest) from Home Assistant's own source at the release.
- The SDK and the tools are each tested against a real Home Assistant in Docker, with an MQTT broker, a pretend ESPHome plug and a pretend Zigbee radio, started clean for every run, and again on Home Assistant OS in a virtual machine. Every tool must be called in that run, and none may show a secret, or the run fails.
- Every read the socket and the web API have is called and checked against what the source says it answers.
- CI runs on every push to main: build, unit tests, the live tests, coverage, golangci-lint, CodeQL, govulncheck, a Trivy scan of the binary, zizmor, actionlint, yamllint, shellcheck, typos, markdownlint, and a check of the vendored dependencies.

## More

- [docs/tools.md](docs/tools.md): every tool
- [docs/audits.md](docs/audits.md): what each audit checks
- [docs/sdk.md](docs/sdk.md): the Go client and how it is generated
- [docs/development.md](docs/development.md): building, testing and the test server
- [docs/ROADMAP.md](docs/ROADMAP.md): what is next
- [CONTRIBUTING.md](CONTRIBUTING.md): how releases are cut
- [CHANGELOG.md](CHANGELOG.md): what changed in each release
