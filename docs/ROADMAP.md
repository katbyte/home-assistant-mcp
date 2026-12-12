# Roadmap

## Done

- A client for all 629 socket commands, generated from Home Assistant's source, with every read swept against a real server.
- A client for all 163 web addresses, generated the same way, with every verb called against a real server or excused by name.
- A connection that refuses changes unless writes are switched on, with subscriptions and a keep-alive.
- Typed ids and dates in the client, and fields that can be cleared or sent as 0.
- A throwaway test server with pretend devices, an automation, a script and a scene.
- Pretend devices the suites control, announced over MQTT: one with a flat battery, one that cannot be reached.
- Read tools for integrations, devices, entities, areas, repairs and the log.
- Nine audits and `audit_all`.

## Next

1. **Home Assistant OS.** Add-ons, host and backups, tested in a virtual machine.
2. **Zigbee.** Which integration, which radio, signal strength, devices that have gone quiet. Needs a pretend radio to test against.
3. **More audits.** Helpers nothing uses, automations that name things that are gone.
4. **Write tools.** Rename and move devices and entities, restart, reload. Off unless asked for, with `dry_run` and a read-back.
5. **Automations.**

## Design rules

1. Read-only unless asked. Deletes need a second switch.
2. Tools report; whoever asked judges.
3. Every tool is tested against a real Home Assistant.
4. No token in any answer.
5. Tools are named by what they act on.
6. A small default set; the rest is asked for.
