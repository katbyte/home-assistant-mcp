# api-defs

What `sdk/homeassistant` and `sdk/homeassistantweb` are generated from. Nothing here is edited by hand.

| File | What | Made by |
|---|---|---|
| `homeassistant-methods-<release>.json` | every socket command, read from Home Assistant's source | `make spec SOURCE=<checkout>` |
| `homeassistant-answers-<release>.json` | the shape of each answer a real Home Assistant gave; no data | `make answers` |
| `homeassistant-<release>/` | pandorest's definitions | `make generate` |
| `homeassistantweb-openapi-<release>.json` | every address of the web API, read from the same source | `make spec SOURCE=<checkout>` |
| `homeassistantweb-answers-<release>.json` | the shape of each answer, or that it is not JSON | `make answers` |
| `homeassistantweb-<release>/` | pandorest's definitions | `make generate` |

See [docs/sdk.md](../docs/sdk.md).
