# Audits

An audit reads everything and reports what it found. It changes nothing and does not decide what to do about it.

Every finding has a severity, a `check` (one word, counted in `by_check`), what it is about, its id for the tool that describes it, and a sentence saying what it means.

| Severity | Means |
|---|---|
| `critical` | it has stopped working |
| `warning` | it is going wrong, or will |
| `notice` | worth knowing; harms nothing yet |

`checked` says how many things were looked at. No findings beside nothing checked means there was nothing to look at, not that all is well.

What fails for one cause is one finding, with a `count`. An integration that is not working stands for its devices and entities, and a device that cannot be reached stands for its entities. `audit_all` gives each cause once.

## audit_integrations

| Check | Severity | Found when |
|---|---|---|
| `failed` | critical | the state is `setup_error`, `migration_error` or `failed_unload` |
| `retrying` | warning | the state is `setup_retry`: what it talks to may be off |
| `disabled` | notice | someone disabled it |

## audit_repairs

One `repair` finding for each repair nobody ignored. Home Assistant's `critical` stays critical, `error` is a warning, `warning` is a notice.

## audit_entities

Disabled entities are left out.

| Check | Severity | Found when |
|---|---|---|
| `unavailable` | warning | the state is `unavailable` |
| `unknown` | notice | the state is `unknown`; normal for a button or a scene |
| `no_state` | notice | Home Assistant keeps a record of it and nothing provides it |

## audit_devices

| Check | Severity | Found when |
|---|---|---|
| `unreachable` | warning | every enabled entity it has is unavailable |
| `no_entities` | notice | it has no entities at all |
| `disabled` | notice | someone disabled it |
| `no_area` | notice | it is in no area; things that are not physical devices are skipped |

## audit_batteries

Looks at entities of device class `battery`.

| Check | Severity | Found when |
|---|---|---|
| `low` | critical | a percentage under 5 |
| `low` | warning | a percentage under `battery_below` (20 by default), or a low-battery sensor that says low |

## audit_updates

Looks at every update entity.

| Check | Severity | Found when |
|---|---|---|
| `waiting` | notice | a newer version is out than the one installed; a skipped version is not reported |

## audit_esphome

Looks at every ESPHome device that is not disabled. In `audit_all`, an offline device is said once by `audit_devices`, and waiting firmware by `audit_updates`.

| Check | Severity | Found when |
|---|---|---|
| `offline` | warning | Home Assistant cannot reach it |
| `unencrypted` | warning | Home Assistant talks to it without an encryption key, so anything on the network can listen in and control it |
| `firmware_behind` | notice | the ESPHome app builds a newer ESPHome than it runs |
| `not_in_app` | notice | it is online and the ESPHome app, used for other devices, has no configuration for it, so its firmware cannot be updated from Home Assistant |

## audit_zigbee

Looks at every device on the network ZHA runs, the radio left out. In `audit_all`, a quiet device whose every entity is unavailable is said once by `audit_devices`.

| Check | Severity | Found when |
|---|---|---|
| `quiet` | warning | it has not been heard from for longer than ZHA waits for a device on mains or battery, so ZHA counts it as gone |
| `weak_signal` | notice | its last message was heard with a link quality under 50 or a signal under -80 dBm |

## audit_machine

Looks at the Home Assistant OS machine. A disk under 2 GB free, network storage that fails and a system the Supervisor calls unhealthy are repairs, which `audit_repairs` reports.

| Check | Severity | Found when |
|---|---|---|
| `disk_low` | notice | under a tenth of the disk is free |
| `disk_worn` | warning | the disk has used nine tenths of the life its maker gives it |
| `no_internet` | warning | the machine does not reach the internet |
| `clock` | notice | its clock is not kept right from the internet |
| `weak_wifi` | notice | it hears its Wi-Fi network at under 40% |

## audit_automations

| Check | Severity | Found when |
|---|---|---|
| `broken` | warning | it did not load: its configuration is wrong |
| `off` | notice | it is turned off |
| `never_ran` | notice | it is on and has never been triggered |

## audit_references

Looks through every automation, script, scene and dashboard, templates included, for entity_ids Home Assistant does not have. Helpers and groups are not looked through.

| Check | Severity | Found when |
|---|---|---|
| `entity_missing` | warning | it names an entity that was renamed or removed |

## audit_backups

| Check | Severity | Found when |
|---|---|---|
| `none` | warning | there is no backup at all |
| `old` | warning | the newest is older than `backup_older_than` days (7 by default) |
| `incomplete` | warning | a backup failed for a location, an add-on or a folder |
| `location_failed` | warning | a backup location could not be read |
| `last_failed` | warning | the last automatic backup tried did not complete |
| `not_scheduled` | notice | no automatic backup is scheduled |
| `not_set_up` | notice | Home Assistant does not run its backup integration |

## audit_names

Looks at devices, entities, areas, floors and integrations. Each finding says whether the name came from the integration or from whoever named it.

| Check | Severity | Found when |
|---|---|---|
| `no_name` | notice | a device or an integration's setup has no name |
| `spaces` | notice | a name starts or ends with a space, or has two together |

## audit_statistics

Looks at the long-term statistics, as Developer tools > Statistics does. Each finding says how to put it right.

| Check | Severity | Found when |
|---|---|---|
| `units_changed` | warning | a sensor's unit changed to one its statistics cannot be converted to, so none are kept |
| `state_class_removed` | warning | a sensor lost its state class, so none are kept |
| `mean_type_changed` | warning | a sensor changed how its mean is worked out |
| `no_state` | notice | statistics are kept of a sensor that is gone |
| `entity_no_longer_recorded` | notice | statistics are kept of a sensor the recorder now leaves out |
| `entity_not_recorded` | notice | a sensor would have statistics, and the recorder leaves it out |

## audit_energy

Looks at the energy dashboard's settings, as its settings page does. Each finding says which list the meter is in. A check is named as Home Assistant names it.

| Check | Severity | Found when |
|---|---|---|
| `entity_unavailable` | notice | a meter or price is unavailable |
| `entity_not_defined` | warning | a meter or price is not there |
| `statistics_not_defined` | warning | no statistics are kept of a meter yet |
| `entity_state_non_numeric`, `entity_negative_state` | warning | it does not read as a number, or reads below zero |
| `entity_unexpected_unit_*`, `entity_unexpected_device_class`, `entity_unexpected_state_class` | warning | it is in a unit, device class or state class the dashboard does not take |
| `recorder_untracked` | warning | the recorder leaves it out |
| `battery_*_without_*` | warning | a battery is measured to or from a grid or solar panels that are not set up |
| `counted_twice` | warning | a device set as under another, and both counted in the grid, so the grid counts it twice |
| `plugged_into` | notice | over three days, a plug's power jumps match another's at the same moments, and the other never draws less: it looks plugged into that one, and is not set under it. A plug that draws the same all day cannot be found this way |

## audit_categories

Looks at the categories of automations, scripts, scenes and helpers.

| Check | Severity | Found when |
|---|---|---|
| `empty` | notice | a category has nothing in it |
| `in_no_category` | notice | on a page with categories, some of its things are in none; one finding with a count |
