# Tools

Tools that change something load only with `--enable-write`, and ones that remove something only with `--enable-delete` as well; with `--ask` too, each asks the person at the client first. Each takes `dry_run`, which says what it would do and does nothing, and answers what it changed and what Home Assistant holds afterwards.

Lists take `limit` (100 by default, 1000 at most) and `offset`, and answer `total` and, while there is more, `next_offset`.

An entity is named by its `entity_id`, a device by its id or exact name (with its area in front, as `kitchen sink plug`, when two share the name), an area by its `area_id` or exact name, an integration by its domain.

## Undo

With `--undo`, each change keeps what it changes in a file first and answers the file's path. The files are in `~/.local/state/home-assistant-mcp/undos/`, named for the thing and the time, such as `automation.porch_lights-2026-12-12-101503.json`. `undo` takes one and puts the thing back. It refuses when the thing was changed again since, unless given `force`, which undoes the later changes too. An undo is kept as well, so it can be undone.

It covers automations, scripts, scenes, dashboards, helpers, areas, floors, labels, zones, categories, to-do items and events, files in the configuration folder, and the settings of devices, entities, apps, the home and the energy dashboard. Actions run, restarts, updates, restores, statistics and integrations cannot be undone, nor one time of a repeating event removed.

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
| `repair_list` | The repairs Home Assistant has raised, the gravest first, each with what it is about. |
| `log_list` | The warnings and errors logged since it started, the latest first. |
| `undo` | Put back what a change made with `--undo` changed, from its file. Loads with `--enable-write`. |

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
| `audit_esphome` | ESPHome devices offline, talked to without encryption, with newer firmware waiting, or missing from the ESPHome app. |
| `audit_zigbee` | Zigbee devices ZHA counts as gone, or heard weakly, and the router a gone one went through. |
| `audit_machine` | The Home Assistant OS machine's disk nearly full or worn out, no internet, a clock not kept right, or weak Wi-Fi. |
| `audit_automations` | Automations that did not load, are off, or never ran. |
| `audit_references` | Automations, scripts, scenes and dashboards that name an entity that is gone. |
| `audit_backups` | No backup, the newest older than `backup_older_than` days (7 by default), or one that failed. |
| `audit_names` | Devices and integrations with no name, and names with stray spaces. |
| `audit_statistics` | Statistics Home Assistant stopped keeping or cannot keep. |
| `audit_energy` | What the energy dashboard cannot use, a device under another counted twice in the grid, and a plug that looks plugged into another. |
| `audit_categories` | Empty categories, and things in none where a page has some. |

## automations

Automations, scripts, scenes and blueprints: what each is set up as, how its runs went, and what changed and why.

| Tool | What it does |
|---|---|
| `automation_get` | One automation: its whole config, whether it is on, when it last ran, and whether a tool can change it. |
| `automation_trace` | The runs of an automation or a script, or one run step by step: what each step did and why it failed. |
| `automation_check` | Whether Home Assistant takes an automation, part by part, and what it names that is not there. |
| `automation_save` | Make an automation, or replace one, from a whole config. Checked first. |
| `automation_update` | Turn an automation on or off, rename it, describe it, or change its mode. |
| `automation_run` | Set an automation off now and say how the run went. |
| `automation_delete` | Remove automations. |
| `script_get` | One script: its whole config and what it asks for when run. |
| `script_save` | Make a script, or replace one, from a whole config. Checked first. |
| `script_run` | Run a script with what it asks for, and answer what it responded. |
| `script_delete` | Remove scripts. |
| `scene_get` | One scene: the entities it sets and what to. |
| `scene_save` | Make a scene from a config, or from how entities are now. |
| `scene_apply` | Apply a scene, or set several entities at once. |
| `scene_delete` | Remove scenes. |
| `blueprint_list` | Blueprints with what each asks for and what is made from it. |
| `blueprint_import` | Import a blueprint from an address, or save one given as text. |
| `blueprint_delete` | Remove blueprints nothing is made from. |
| `logbook_list` | What changed and when, and what caused it. |
| `history_get` | What entities' states were over a time. |
| `template_render` | Render a template against the home as it is. |
| `condition_test` | Whether a condition passes now. |

Only automations, scripts and scenes kept in `automations.yaml`, `scripts.yaml` and `scenes.yaml` can be changed or removed, as in the app. Ones written in `configuration.yaml` are read and left alone.

## devices

Change devices and entities as their pages in the app do, and remove what is left behind.

| Tool | What it does |
|---|---|
| `device_update` | Rename a device, move devices to an area, label them, or disable or enable them. |
| `device_delete` | Remove devices with their entities, where their integration allows it. |
| `entity_update` | Rename an entity or change its `entity_id`, or give it back the one Home Assistant would make, with `update_uses` changing what names it to match; change its icon, area, labels, category or voice names; show or hide it, to Assist too; enable or disable it; set a sensor's unit and decimal places. |
| `entity_delete` | Remove entities nothing provides any more. |
| `entity_used_by` | What names entities, before renaming or removing them: automations, scripts, scenes, dashboards and the energy dashboard. |
| `icon_suggest` | Icons for an entity or for words, from the ones Home Assistant offers. |

An integration may not let a device go, often only once it is gone; the tool says so and removes nothing. An entity still provided is kept: disable it, or remove its device.

## areas

The places of the home and what sorts its things: areas, floors, labels, zones, and the categories of automations, scripts, scenes and helpers.

| Tool | What it does |
|---|---|
| `area_create` | Make an area with its floor, icon, voice names, labels and temperature and humidity sensors. |
| `area_update` | Rename an area or change any of those. |
| `area_delete` | Remove areas; what was in them is left in no area. |
| `floor_list` | Floors with their level and how many areas are on each. |
| `floor_create` | Make a floor with its level, icon and voice names. |
| `floor_update` | Rename a floor or change any of those. |
| `floor_delete` | Remove floors; their areas are kept. |
| `label_list` | Labels with how many devices, entities and areas each is on. |
| `label_create` | Make a label with its color, icon and description. |
| `label_update` | Rename a label or change any of those. |
| `label_delete` | Remove labels and take them off everything. |
| `zone_list` | Zones with their radius and icon. |
| `zone_create` | Make a zone where it is given, with its radius and icon. |
| `zone_update` | Rename, move or resize a zone. |
| `zone_delete` | Remove zones. |
| `category_list` | Categories of each page, with what is in each. |
| `category_create` | Make a category with its icon. |
| `category_update` | Rename a category or change its icon. |
| `category_delete` | Remove categories; what was in them is left in none. |

## integrations

Add, set up and change integrations as Settings > Devices & services does.

| Tool | What it does |
|---|---|
| `integration_discovered` | What Home Assistant found and offers to set up, and setups that need signing in again. |
| `integration_diagnostics` | What an integration gives for debugging a setup or one device, as Download diagnostics does; `path` picks one part. |
| `integration_add` | Start setting up an integration, and see the questions it asks. |
| `integration_flow` | Answer a setup's questions, pick from its menu, or stop it. |
| `integration_options` | Start changing a setup's options, or what it was set up with. |
| `integration_update` | Rename a setup, enable or disable it, and choose whether it polls and adds new entities enabled. |
| `integration_reload` | Reload setups. |
| `integration_ignore` | Ignore what was found. |
| `integration_delete` | Remove setups with their devices and entities, or stop ignoring one. |

## helpers

Make and change helpers as Settings > Devices & services > Helpers does: toggles, buttons, numbers, dropdowns, texts, dates and times, counters, timers and schedules.

| Tool | What it does |
|---|---|
| `helper_list` | The helpers, with each one's entity, state and settings. |
| `helper_create` | Make a helper of any kind, with its settings. |
| `helper_update` | Rename a helper, or change its icon or settings. |
| `helper_delete` | Remove helpers and their entities. |

## dashboards

Make and change dashboards as Settings > Dashboards and each dashboard's editor do, a whole dashboard, a view or a card at a time.

| Tool | What it does |
|---|---|
| `dashboard_list` | The dashboards, with each one's views and how many cards each has. |
| `dashboard_get` | A dashboard's views and cards as saved, or one view's, with where each card is. |
| `dashboard_create` | Make a dashboard, with its title, url, icon and place in the sidebar. |
| `dashboard_update` | Rename a dashboard, or change its icon or who sees it. |
| `dashboard_save` | Replace a dashboard's views and cards, or replace or add one view. |
| `dashboard_delete` | Remove dashboards, or the cards saved for the Overview. |
| `dashboard_card_add` | Add a card to a view or a section. |
| `dashboard_card_update` | Replace one card. |
| `dashboard_card_move` | Move a card within its view, or to another section or view. |
| `dashboard_card_remove` | Remove cards, answering each as it was. |

## todos

Keep to-do lists as the app's To-do lists page does. What can be done to items depends on the list: the shopping list takes only a summary, a local to-do list takes due dates and descriptions too.

| Tool | What it does |
|---|---|
| `todo_list` | The to-do lists, with how many items are open and what each lets be done. |
| `todo_get` | A list's items in order: done or not, when due, and their description. |
| `todo_item_add` | Add an item, with when it is due and a description. |
| `todo_item_update` | Rename an item, tick it off or put it back, or change when it is due or its description. |
| `todo_item_move` | Move an item to another place in its list. |
| `todo_item_remove` | Remove items, or every item that is done. |

## calendars

Read and keep calendars as the app's Calendar page does. Only calendars that allow it, such as a local calendar, let events be made, changed or removed.

| Tool | What it does |
|---|---|
| `calendar_list` | The calendars, with the event on now or next. |
| `calendar_get` | A calendar's events over a stretch of time, a week from now unless told. |
| `calendar_event_create` | Make an event, all day or timed, once or repeating. |
| `calendar_event_update` | Change an event, or for a repeating one a single time, or a time and those after it. |
| `calendar_event_delete` | Remove an event, a single time of a repeating one, or a time and those after it. |

## statistics

Long-term statistics, as Developer tools > Statistics does.

| Tool | What it does |
|---|---|
| `statistic_list` | The statistics kept, with their unit and where they come from. |
| `statistic_get` | Statistics over a time, a value per 5 minutes, hour, day, week or month. |
| `statistic_update` | Fix the unit a statistic is kept in, or adjust a running sum from an hour on. |
| `statistic_import` | Write hours of a statistic in, as for a meter read elsewhere before Home Assistant read it. |
| `statistic_delete` | Remove the statistics kept for something. |

## energy

The energy dashboard's settings, as Settings > Dashboards > Energy does.

| Tool | What it does |
|---|---|
| `energy_get` | The grid, solar panels, batteries, meters and devices set up, each with what is wrong with it. |
| `energy_update` | Replace any of those lists; the rest are kept. |

## marketplace

The Marketplace, which took the place of HACS in 2026.11: integrations, dashboard cards, templates and themes other people publish on GitHub.

| Tool | What it does |
|---|---|
| `marketplace_list` | What it offers and what is installed, with versions, waiting updates and what was taken off its list. |
| `marketplace_get` | One repository: what it needs, and with `--enable-write` its versions and readme. |
| `marketplace_install` | Install one, or another version of it; says when a restart is needed. |
| `marketplace_uninstall` | Uninstall what was installed. |
| `marketplace_repository_add` | Add a GitHub repository of your own to its list. |
| `marketplace_repository_remove` | Take one added by hand off the list. |

## esphome

The ESPHome devices, as Home Assistant knows them. Building and editing their firmware is the ESPHome app's, which this does not reach; `update_install` installs new firmware.

| Tool | What it does |
|---|---|
| `esphome_list` | Each device: online or not, the ESPHome version it runs, newer firmware waiting, whether the ESPHome app has it, and whether it is encrypted. Never the key. |

## zigbee

The Zigbee network ZHA, Home Assistant's own Zigbee integration, runs. Devices from Zigbee2MQTT come over MQTT and are not here.

| Tool | What it does |
|---|---|
| `zigbee_get` | The radio, where it is reached and its firmware, the channel, how many devices are on it and how many are gone, and its backups. Never the keys. |
| `zigbee_list` | Each device: router or not, mains or battery, how well it is heard, what it reaches the network through, when it was last heard from, and whether ZHA counts it as gone. |
| `zigbee_links` | One device's links: what it reaches the network through, what goes through it, and who hears whom and how well. |
| `zigbee_scan` | Have ZHA ask every router who it hears now, rather than at its next look every four hours. |
| `zigbee_attributes` | A device's settings and readings as ZHA last heard them, such as a sensor's sensitivity or battery voltage. |
| `zigbee_permit` | Let devices join for a while, through one chosen router or any, and say what joined. |
| `zigbee_remove` | Take devices off the Zigbee network with their entities. |
| `zigbee_reconfigure` | Set a device up again, to mend one that stopped reporting without pairing it again. |
| `zigbee_backup` | Back the network up now. |
| `zigbee_update` | Change how long ZHA waits before it counts a device as gone. |
| `zigbee_bind` | Bind a remote or switch straight to a bulb, plug, blind or ZHA group, so it works with Home Assistant down. |
| `zigbee_unbind` | Take a binding away. |

## apps

Install and run the apps Home Assistant OS keeps beside Home Assistant, called add-ons before 2026, as Settings > Apps does. A Home Assistant with no Supervisor, as in a container, has none.

| Tool | What it does |
|---|---|
| `app_list` | The apps installed, with their version and whether they are started, or what the store offers. |
| `app_get` | One app's settings, ports and the end of its log. |
| `app_install` | Install an app from the store. |
| `app_update` | Change an app's options, ports, and whether it starts with the machine. |
| `app_start` | Start an app. |
| `app_stop` | Stop an app. |
| `app_restart` | Restart an app, so it takes up changed settings. |
| `app_uninstall` | Uninstall apps, and with `remove_files` their files too. |

## machine

The machine Home Assistant OS runs on, as Settings > System > Hardware and Network do. A Home Assistant with no Supervisor, as in a container, has none.

| Tool | What it does |
|---|---|
| `machine_get` | Its name, system and board, its disk and how full and worn it is, whether it reaches the internet, each network interface and the network storage it reaches. |
| `machine_update` | Rename it, or set how an interface gets its address: from the router, by hand, or turned off. |
| `machine_restart` | Restart the machine and wait for Home Assistant to come back. |

## server

Look after Home Assistant itself, as Settings > System and Developer tools > YAML do.

| Tool | What it does |
|---|---|
| `server_check` | Check the configuration files, and say what is wrong. |
| `server_http` | Read the web server's settings, and whether they come from `configuration.yaml` or Home Assistant's own copy. |
| `server_reload` | Reload configuration.yaml, all of it or some parts. |
| `server_restart` | Restart Home Assistant and wait for it to come back. |
| `server_update` | Change the home's name, place, units, time zone, currency, country, language and addresses. |
| `log_level` | Turn one integration's debug logging on or off. |
| `update_install` | Install an update. |
| `update_skip` | Skip an update's newest version, or stop skipping it. |
| `repair_ignore` | Ignore a repair, or stop ignoring it. |
| `file_get` | Read a YAML file in the configuration folder, such as `configuration.yaml`, with passwords and keys shown as `<hidden>`. |
| `file_update` | Change a YAML file, or make one, then check the configuration and put the file back if the change broke it or brought a warning; `force` keeps one that only warns. |

The file tools go through the File editor app, which has to be installed and started; Home Assistant has no other way to its files. They never read or change `secrets.yaml` or hidden folders such as `.storage`. A hidden value keeps its value through a change.

## backups

List, make and restore backups, as Settings > System > Backups does. `--toolsets all` leaves out `backup_restore`, which loads only when `backups` is asked for by name and deletes are on: a restore loses whatever changed since the backup was made.

| Tool | What it does |
|---|---|
| `backup_list` | The backups, newest first, with what each holds and where it is kept. |
| `backup_create` | Make a backup and wait for it. |
| `backup_restore` | Restore a backup, and wait for Home Assistant to restart. On Home Assistant OS, its apps and folders too. |

## actions

Run any action, as Developer tools > Actions does. `--toolsets all` leaves out `service_call`, which loads only when `actions` is asked for by name: an action can unlock a door as readily as turn on a light.

| Tool | What it does |
|---|---|
| `service_list` | List the actions there are, what each acts on and the fields it takes. |
| `service_call` | Run an action on entities, devices, areas, floors or labels. Stopping Home Assistant or its machine is refused. |

## What is left out on purpose

`server_info` and `server_update` do not say where the home is on a map, and `zone_list` does not say where each zone is. No tool needs it. An undo file of the home's settings or a zone holds it, on this machine only.

`integration_flow` never shows a password or a key a setup already has.

An undo file of a changed file holds it whole, passwords too, on this machine only.

A log line that quotes an address loses the sign-in and key on it.
