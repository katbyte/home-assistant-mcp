# home-assistant-mcp - a Home Assistant MCP server, CLI and Go SDK

An MCP server for looking after a Home Assistant from an AI client such as Claude Code. It is for checking and administering a home first: what is set up, what is broken, what is unreachable, what is running low. Writing automations is not here yet.

It only reads unless told otherwise. Every tool is tested against a real Home Assistant.

Built for Home Assistant 2026.12.1. `server_info` says so when the one it reaches runs another release.

## Install

```sh
go install github.com/katbyte/home-assistant-mcp@latest
```

## Quick start

Make a long-lived access token in Home Assistant: your profile, Security, Long-lived access tokens. Put it and the address in `~/.home-assistant-mcp`:

```sh
SERVER=http://homeassistant.local:8123
TOKEN=<the token>
```

Check it connects, then register it with your client:

```sh
home-assistant-mcp info
claude mcp add home-assistant -- home-assistant-mcp serve
```

Use an administrator's token. Home Assistant refuses other users most of what these tools ask, and it has no read-only token, so reading only is this server's job: see below.

## What is here

| Toolset | Tools | For |
|---|---|---|
| `core` | 9 | which Home Assistant this is, its integrations, devices, entities and areas, the repairs it has raised and the errors it has logged |
| `audit` | 10 | finding what is wrong; each only reports |

`core` and `audit` load by default. [docs/tools.md](docs/tools.md) lists every tool, and `home-assistant-mcp tools` prints what the current settings would register.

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
| `audit_automations` | automations that did not load, are turned off, or never ran |
| `audit_backups` | no backup, an old one, or one that failed |
| `audit_names` | devices with no name, and names with stray spaces |

An audit reports and leaves the judgement to whoever asked. [docs/audits.md](docs/audits.md) says what each check means.

## Settings

Each is a flag, an environment variable, or a line in `~/.home-assistant-mcp` (or `./.home-assistant-mcp`, which wins).

| Flag | Environment | What it does |
|---|---|---|
| `--server` | `HOME_ASSISTANT_SERVER` | the address, as a browser takes it |
| `--token` | `HOME_ASSISTANT_TOKEN` | the long-lived access token |
| `--enable-write` | `HOME_ASSISTANT_ENABLE_WRITE` | register tools that change something |
| `--enable-delete` | `HOME_ASSISTANT_ENABLE_DELETE` | register tools that delete; needs `--enable-write` |
| `--toolsets` | `HOME_ASSISTANT_TOOLSETS` | which groups to load: `all`, `core`, `audit`, or a family such as `device` |
| `--allow-tools` | `HOME_ASSISTANT_ALLOW_TOOLS` | tools to add by name or pattern |
| `--deny-tools` | `HOME_ASSISTANT_DENY_TOOLS` | tools to leave out |
| `--listen` | `HOME_ASSISTANT_LISTEN` | serve over HTTP at this address in place of stdio |
| `--auth-token` | `HOME_ASSISTANT_AUTH_TOKEN` | the bearer token HTTP clients must send |

No tool that changes anything exists yet, so `--enable-write` adds no tool today. Without it the connection itself also refuses every command that changes something, whatever tool asked.

## Use it from Go

`sdk/homeassistant` has a method for every one of the 629 commands Home Assistant takes over its socket. `sdk/homeassistantws` is the connection it calls through. `sdk/homeassistantweb` has one for each of the 194 verbs of its web API.

```go
conn, _ := homeassistantws.New("http://homeassistant.local:8123", token, homeassistantws.ReadsOnly(homeassistant.IsRead))
defer conn.Close()

ha, _ := homeassistantclient.New(conn)
devices, err := ha.ConfigDeviceRegistry.List(ctx)
```

`ReadsOnly` makes the connection refuse any command that changes something. Leave it out to write.

[docs/sdk.md](docs/sdk.md) says how both are generated and how far they are typed.

## More

- [docs/tools.md](docs/tools.md): every tool
- [docs/audits.md](docs/audits.md): what each audit checks
- [docs/sdk.md](docs/sdk.md): the Go client and how it is generated
- [docs/development.md](docs/development.md): building, testing and the test server
- [docs/ROADMAP.md](docs/ROADMAP.md): what is next
- [CONTRIBUTING.md](CONTRIBUTING.md): how releases are cut
- [CHANGELOG.md](CHANGELOG.md): what changed in each release
