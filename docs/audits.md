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

## audit_automations

| Check | Severity | Found when |
|---|---|---|
| `broken` | warning | it did not load: its configuration is wrong |
| `off` | notice | it is turned off |
| `never_ran` | notice | it is on and has never been triggered |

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
