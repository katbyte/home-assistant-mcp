# Roadmap

## Done

- A client for all 629 socket commands, generated from Home Assistant's source, with every read swept against a real server.
- A client for all 163 web addresses, generated the same way, with every verb called against a real server or excused by name.
- A connection that refuses changes unless writes are switched on, with subscriptions and a keep-alive.
- Typed ids and dates in the client, and fields that can be cleared or sent as 0.
- A throwaway test server with pretend devices, an automation, a script and a scene.
- Pretend devices the suites control, announced over MQTT: one with a flat battery, one that cannot be reached.
- Read tools for integrations, devices, entities, areas, repairs and the log.
- Twelve audits and `audit_all`.
- Automations, scripts, scenes and blueprints: read, trace, check, save, run and remove, with the logbook, history, templates and conditions to debug them.
- Devices and entities: rename, move, label, hide, disable and remove them, and suggest icons.
- Areas, floors, labels, zones and categories: list, make, change and remove them.
- Integrations: add, set up, change, reload, ignore and remove them.
- Helpers: list, make, change and remove them.
- Dashboards: make them and change them a view or a card at a time.
- To-do lists and calendars: add, change and remove items and events.
- Apps on Home Assistant OS: install, set up, start, stop and remove them, tested in a virtual machine with an app of its own.
- The server: check, reload, restart, settings, debug logging, updates and repairs.
- Backups: list, make and restore them, restoring off unless asked for by name.
- Running any action, off unless asked for by name.
- Long-term statistics: read, fix and remove them, and write past hours in.
- The energy dashboard: read and set it up.
- The Marketplace: find, install, update and remove what it offers.
- ESPHome devices: list and audit them, tested against a pretend plug ESPHome builds.
- Zigbee: ZHA's radio and devices, those gone quiet or heard weakly, which device each reaches the network through, and pairing, removing, setting up again and binding devices, backups and settings, tested against a pretend radio.
- The Home Assistant OS machine: its disk, network and storage, renamed, readdressed and restarted.
- The YAML files in the configuration folder: read and changed through the File editor app, passwords hidden, checked and put back when a change breaks them.
- Undo: with `--undo`, each change keeps a file that puts it back.

## Next

1. **More audits.** Helpers nothing uses, automations that name things that are gone.

## Design rules

1. Read-only unless asked. Deletes need a second switch.
2. Tools report; whoever asked judges.
3. Every tool is tested against a real Home Assistant.
4. No token in any answer.
5. Tools are named by what they act on.
6. A small default set; the rest is asked for.
