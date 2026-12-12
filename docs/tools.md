# Tools

Every tool only reads. Lists take `limit` (100 by default, 1000 at most) and `offset`, and answer `total` and, while there is more, `next_offset`.

An entity is named by its `entity_id`, a device by its id or exact name, an area by its `area_id` or exact name, an integration by its domain.

## core

| Tool | What it does |
|---|---|
| `server_info` | The release Home Assistant runs, whether it is running, safe or recovery mode, its name and time zone, and whose token this is. Call it first. |
| `integration_list` | Each integration set up: whether it loaded and why not, how it was set up, and how many devices and entities it brought. |
| `device_list` | Devices with manufacturer, model, integration, area and entity count. Filter by name, area (`none` for no area), integration or manufacturer. |
| `device_get` | One device with its versions, serial number and every entity it has. |
| `entity_list` | Entities with state, unit, integration, device and area; disabled ones too. Filter by name, domain, state, area, integration, device class or disabled. |
| `entity_get` | One entity with every attribute it reports and what Home Assistant records about it. |
| `area_list` | Areas with their floor and how many devices and entities are in each. |
| `repair_list` | The repairs Home Assistant has raised, the gravest first. |
| `log_list` | The warnings and errors logged since it started, the latest first. |

## audit

| Tool | What it does |
|---|---|
| `audit_all` | Runs every audit and answers one list, the gravest first. |
| `audit_integrations` | Integrations that failed, are retrying, or are disabled. |
| `audit_repairs` | Open repairs, rated as Home Assistant rates them. |
| `audit_entities` | Entities that are unavailable, unknown, or have nothing providing them. |
| `audit_devices` | Devices that are unreachable, have no entities, are disabled, or are in no area. |
| `audit_batteries` | Batteries under `battery_below` percent (20 by default). |
| `audit_updates` | Updates that are waiting, with both versions. |
| `audit_automations` | Automations that did not load, are off, or never ran. |
| `audit_backups` | No backup, the newest older than `backup_older_than` days (7 by default), or one that failed. |
| `audit_names` | Devices and integrations with no name, and names with stray spaces. |

## What is left out on purpose

`server_info` does not say where the home is on a map. No tool needs it.

A log line that quotes an address loses the sign-in and key on it.
