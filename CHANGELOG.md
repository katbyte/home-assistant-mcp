# Changelog

## Unreleased

- **What an integration gives for debugging.** `integration_diagnostics` reads a setup's or a device's, as Download diagnostics does; `path` picks one part.
- **Installing a branch no longer says it failed.** `marketplace_install` with `version: main` says which commit it got.
- **Ask before a change.** With `--ask` beside `--enable-write`, each change and delete waits for a yes at the client.
- **Built with go-kt v0.12.1.** Over HTTP it also serves clients on the newest MCP version.
- **The token never crosses the network as plain text.** A Home Assistant over `http://` is refused unless `--allow-http-for` names it or `--allow-http` allows any.
- **A mistyped settings line is no longer logged.** The error names the file, not the line, which may hold a key.
- **One settings file, in your home folder.** Breaking: one in the current folder is no longer read; `--config` names another.
- **A name in the settings file that is no setting stops the start.** Before, it did nothing.
- **`--read-only` is gone.** Breaking: drop it, as every tool only reads unless `--enable-write` is given.
- **How much is logged is a setting.** `--log debug`, or `LOG=debug` in the settings file.
- **A Go program can name itself to Home Assistant.** `WithUserAgent` sets what the generated clients send.
- **Signed releases**, each with a record of how it was built. `gh attestation verify` checks a download or the image.

## 0.3.1 (2026-12-19)

- **Built with go-kt v0.9.8.** Nothing changes in what the tools do.

## 0.3.0 (2026-12-19)

- **Which device a Zigbee sensor goes through.** `zigbee_list` and `zigbee_links` show who reaches the network through whom; `zigbee_scan` looks again now.
- **Weak Zigbee sensors judged by their own link.** `audit_zigbee` also says when the router a gone device went through is gone too.
- **Pair and remove Zigbee devices.** `zigbee_permit` lets one join through a chosen router; `zigbee_remove` takes one off.
- **More Zigbee care.** Set a device up again, bind a remote to a light, back up, read settings, and set when one counts as gone.
- **An old Zigbee radio left behind.** `audit_zigbee` finds one, and `zigbee_remove` takes it off.
- **Times in the home's own zone.** Every time carries its offset; `--time-zone` picks another zone.
- **No false warning for a device step.** A check no longer says an entity named by its internal id does not exist.
- **The web server's settings.** `server_http` says whether they still come from `configuration.yaml`.
- **Hubs and bridges are not leftovers.** `audit_devices` no longer calls a working integration's own device left behind.
- **`file_get` reads without `--enable-write`.**
- **`integration_discovered` no longer fails** when a found device's key is a list.
- **Past readings can be written in.** `statistic_import` writes hours of a statistic, as for a meter read elsewhere first.
- **The Marketplace.** Find, install, update and remove integrations, cards and themes with the `marketplace` toolset.
- **A form's suggestions are kept.** An answer left out sends what the form suggests, as the app does; `""` clears it.
- **Every helper listed.** `helper_list` also shows groups, templates and other helpers set up as integrations.
- **What Home Assistant uses of the machine.** `machine_get` gives its memory and what Home Assistant and the Supervisor use.
- **Repairs say what they are about.** `repair_list` and `audit_repairs` give the name and reason behind each.
- **Less memory.** An idle server holds a quarter less, from start-up on, and a big answer takes less to read and to send.
- **SDK: ZHA's neighbours and routes typed.** A ZHA device's `Neighbors` and `Routes` hold records, not `[]any`.

## 0.2.0 (2026-12-13)

- **The licence is now AGPL-3.0.** Anyone who runs a changed copy for others over a network must share their changes.
- **Changing a home, not only reading it.** Write tools load with `--enable-write`, removing ones with `--enable-delete` too; each takes `dry_run`.
- **Automations, scripts, scenes and blueprints.** Read, debug, save, run and remove them with the `automations` toolset.
- **Devices and entities.** Rename, move, label, hide, disable and remove them, and find icons, with the `devices` toolset.
- **Areas, floors, labels and zones.** List, make, change and remove them with the `areas` toolset.
- **Integrations.** Add, set up, change, reload, ignore and remove them with the `integrations` toolset.
- **Helpers.** List, make, change and remove toggles, counters, timers, schedules and the rest with the `helpers` toolset.
- **Dashboards.** Make dashboards and change them a view or a card at a time with the `dashboards` toolset.
- **To-do lists and calendars.** Add, tick off and remove items, and make and change events, with the `todos` and `calendars` toolsets.
- **Apps (add-ons).** Install, set up, start, stop and remove Home Assistant OS apps, and read their logs, with the `apps` toolset.
- **Looking after the server.** Check, reload and restart it, change its settings and install updates with the `server` toolset.
- **Backups.** List, make and restore them with the `backups` toolset; restoring loads only when asked for by name.
- **Running actions.** Turn lights on, send notifications and more with the `actions` toolset, loaded only when asked for by name.
- **Statistics.** Read long-term statistics, fix their units and sums, and remove them, with the `statistics` toolset.
- **The energy dashboard.** Read and set it up with the `energy` toolset.
- **Categories.** Sort automations, scripts, scenes and helpers into categories with the `areas` toolset and `entity_update`.
- **Five more audits.** `audit_statistics`, `audit_energy`, `audit_categories`, `audit_machine`, and `audit_references` for what names an entity that is gone.
- **ESPHome devices.** `esphome_list` and `audit_esphome` show which are offline, behind, unencrypted or missing from the ESPHome app.
- **Zigbee.** `zigbee_get`, `zigbee_list` and `audit_zigbee` show ZHA's radio and channel, and devices gone quiet or heard weakly.
- **The Home Assistant OS machine.** Read its disk and network, rename it, set its addresses and restart it with the `machine` toolset.
- **Configuration files.** `file_get` and `file_update` read and change YAML like `configuration.yaml` through the File editor app, hiding passwords and putting back a breaking change.
- **A plug plugged into another is found.** `audit_energy` matches their power over three days.
- **Offline ESPHome devices are found.** Their status sensor no longer hides them from `audit_devices`.
- **Firmware installs wait for the device.** `update_install` answers once the device runs the new version.
- **Undo.** With `--undo`, each change keeps a file that `undo` puts back.
- **Renaming an entity without breaking what uses it.** `entity_used_by` finds what names it; `update_uses` changes those to the new name.
- **Devices that share a name.** Ask for one with its area in front, as "kitchen sink plug".
- **SDK: one `Context` type.** `StateContext`, `CallServiceResultContext` and `TraceGetResultContext` are now `homeassistant.Context`.
- **SDK: free-form answers kept whole.** History attributes, blueprint selectors, saved automations, scripts and scenes, and action responses keep every field.
- **SDK: entity aliases keep the entity's own name.** It is nil in `EntityEntry.Aliases`, and can be sent back.
- **SDK: setup and repair answers read whole.** A stopped setup keeps its `Reason`; repair placeholders can be numbers; refusals name the field.
- **SDK: helpers hold every setting.** A schedule's days are lists of `ScheduleTime`, sent and answered.
- **SDK: the web client can read only.** `homeassistantweb.ReadsOnly` refuses anything that changes something.
- **SDK: a connection that only reads can read the Supervisor.** A `supervisor/api` get is let through.
- **SDK: statistics and webhooks read whole.** Statistics answer `Change`, `State` and `Sum` as numbers; webhooks answer `WebhookListResultItem`.
- **SDK: more answers typed.** ESPHome's and ZHA's reads and an app page's address and session answer records; `Device.Connections` is `[][]string`.
- **Built with Go 1.27.5, which closes a hole that let a forged certificate pass as real.**

## 0.1.1 (2026-12-11)

- **Security fixes.** Built with Go 1.27.4 and golang.org/x/text 0.45.0, which fix three flaws found in 0.1.0.

## 0.1.0 (2026-12-11)

- **First version.** 19 read-only tools, and Go clients for every socket command and web address of Home Assistant 2026.12.1.
