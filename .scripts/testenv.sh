#!/usr/bin/env bash
#
# Bring up a throwaway Home Assistant in Docker with an MQTT broker beside it, make its owner and a long-lived token, and print the environment
# the live test suites need.
#
#   eval "$(.scripts/testenv.sh up)"   # start, export HOME_ASSISTANT_*
#   .scripts/testenv.sh down           # stop and remove everything
#   .scripts/testenv.sh logs           # what the server wrote about itself
#
# .scripts/haosenv.sh does the same in a Home Assistant OS machine, with the functions here.
#
# This script only does what home-assistant-mcp cannot: write the configuration file Home Assistant starts from, run the containers, and answer
# the questions a new Home Assistant asks whoever opens it first. Everything after that is the test suites' job, through the client and the
# tools, so those are exercised rather than bypassed.
#
# The configuration file loads what a new install loads (default_config) and Home Assistant's two integrations of pretend devices, demo and
# kitchen_sink, which are only added from that file. The broker is there for the pretend devices the suites make themselves: a device announced
# over MQTT is one Home Assistant sets up like any other, and it is how Zigbee2MQTT's devices reach it too. Beside them runs a pretend ESPHome
# plug, built by ESPHome itself to run as a program, with a key made for the run, and a pretend Zigbee radio with three devices on its network
# (.scripts/pretend-radio.py): the suites set both up as real ones are.
#
# Nothing here is reachable from another machine: both ports are published on 127.0.0.1 only.

set -euo pipefail

# pinned to the release the client is generated from (api-defs). To move to another, set HOME_ASSISTANT_TEST_IMAGE, run make spec and make
# generate against that release's source, and bump this.
IMAGE="${HOME_ASSISTANT_TEST_IMAGE:-ghcr.io/home-assistant/home-assistant:2026.12.1}"
BROKER_IMAGE="${HOME_ASSISTANT_TEST_BROKER_IMAGE:-eclipse-mosquitto:2.0.22}"
ESPHOME_IMAGE="${HOME_ASSISTANT_TEST_ESPHOME_IMAGE:-ghcr.io/esphome/esphome:2026.11.3}"
PORT="${HOME_ASSISTANT_TEST_PORT:-18123}"
BROKER_PORT="${HOME_ASSISTANT_TEST_BROKER_PORT:-$((PORT + 1))}"
NAME="${HOME_ASSISTANT_TEST_CONTAINER:-home-assistant-mcp-test}"
BROKER="${NAME}-mqtt"
ESPHOME="${NAME}-esphome"
# the pretend ESPHome plug's node name, which its configuration and the program ESPHome builds from it are named for
ESPHOME_NODE="suite-esphome-plug"
ZIGBEE="${NAME}-zigbee"
NETWORK="${NAME}-net"
# not TMPDIR: on macOS that is /var/folders/..., which Docker Desktop and Colima do not share by default, and the bind mounts come up empty
DATA="${HOME_ASSISTANT_TEST_DATA:-${HOME}/.cache/home-assistant-mcp/testenv/default}"
URL="http://127.0.0.1:${PORT}"
# the owner's name and password are strings nothing else here is called: the suites read everything a tool says for them, and a password that
# is also a device's name would be "shown" by every list of devices
USERNAME="suite-owner"
PASSWORD="an-0wner-passw0rd-for-the-suites"
TOKEN_NAME="home-assistant-mcp-test"
# the port Home Assistant listens on in its own container
INSIDE_PORT=8123

log() { echo "==> $*" >&2; }

# home_exec runs a command in the Home Assistant, with stdin, and home_logs prints what it wrote about itself. .scripts/haosenv.sh replaces both.
home_exec() { docker exec -i "$NAME" "$@"; }
home_logs() { docker logs "$NAME" 2>&1; }

# configuration writes the file Home Assistant starts from.
configuration() {
  mkdir -p "${DATA}/config"
  cat > "${DATA}/config/configuration.yaml" <<EOF
# written by home-assistant-mcp's .scripts/testenv.sh for a throwaway server
homeassistant:
  name: home-assistant-mcp test
  time_zone: UTC
  country: CA
  unit_system: metric

default_config:

# Home Assistant's own pretend devices, which are only added from this file
demo:
kitchen_sink:

# the files the web API writes automations, scripts and scenes to, as a Home Assistant set up by its own first start has them
automation: !include automations.yaml
script: !include scripts.yaml
scene: !include scenes.yaml

# an automation, a script and a scene of the suites' own, over the pretend devices
automation suite:
  - id: suite_automation
    alias: Suite Automation
    triggers:
      - trigger: state
        entity_id: light.bed_light
        to: "on"
    actions:
      - action: light.turn_on
        target:
          entity_id: light.ceiling_lights

script suite:
  suite_script:
    alias: Suite Script
    sequence:
      - action: light.turn_on
        target:
          entity_id: light.bed_light

scene suite:
  - id: suite_scene
    name: Suite Scene
    entities:
      light.bed_light: "on"

# a panel of the suites' own, as an add-on or a custom card adds one: what it is set up with is a record, where the built-in panels' is text
panel_custom:
  - name: suite-panel
    sidebar_title: Suite Panel
    url_path: suite-panel
    module_url: /local/suite-panel.js

# a speech engine of the older kind, set up from this file, which is listed by name where the newer kind is not. It never speaks, so its key is
# never used.
tts:
  - platform: voicerss
    api_key: suite-not-a-real-key

logger:
  default: warning
EOF

  # a blueprint Home Assistant serves itself at /local/, for the suites to import from an address as one is from the web; the folder has to be
  # there when it starts for it to serve it
  mkdir -p "${DATA}/config/www"
  cat > "${DATA}/config/www/suite_import_blueprint.yaml" <<'EOF'
blueprint:
  name: Suite Imported Blueprint
  description: Turn a light on when an event is fired.
  domain: automation
  input:
    light:
      name: Light
      selector:
        entity:
          domain: light
triggers:
  - trigger: event
    event_type: suite_blueprint_go
actions:
  - action: light.turn_on
    target:
      entity_id: !input light
EOF

  # empty, and left alone when a run before this one wrote to them
  [ -f "${DATA}/config/automations.yaml" ] || echo '[]' > "${DATA}/config/automations.yaml"
  [ -f "${DATA}/config/scenes.yaml" ] || echo '[]' > "${DATA}/config/scenes.yaml"
  [ -f "${DATA}/config/scripts.yaml" ] || : > "${DATA}/config/scripts.yaml"

  # web settings for a home reached through a proxy, kept where Home Assistant keeps the ones its owner confirmed. Written in the configuration
  # file instead, they would only be tried, on 8123 whatever the port, and undone five minutes later. Beside them, a change its owner tried that
  # could not start, which is kept to say why and never tried again.
  mkdir -p "${DATA}/config/.storage"
  cat > "${DATA}/config/.storage/http" <<EOF
{
  "version": 3,
  "minor_version": 2,
  "key": "http",
  "data": {
    "stable": {
      "server_port": ${INSIDE_PORT},
      "ssl_peer_certificate_remote": false,
      "cors_allowed_origins": ["https://cast.home-assistant.io"],
      "use_x_forwarded_for": true,
      "trusted_proxies": ["127.0.0.1/32"],
      "login_attempts_threshold": -1,
      "ip_ban_enabled": true,
      "ssl_profile": "intermediate_v6",
      "use_x_frame_options": true,
      "created_at": "2026-12-01T00:00:00+00:00",
      "error": null,
      "error_message": null
    },
    "pending": {
      "server_port": 8443,
      "ssl_peer_certificate_remote": false,
      "cors_allowed_origins": ["https://cast.home-assistant.io"],
      "login_attempts_threshold": -1,
      "ip_ban_enabled": true,
      "ssl_profile": "intermediate_v6",
      "use_x_frame_options": true,
      "created_at": "2026-12-02T00:00:00+00:00",
      "error": "apply_failed",
      "error_message": "address already in use"
    },
    "yaml_migration_done": true
  }
}
EOF

  # an entity whose integration is gone, as a home has after one is removed: Home Assistant keeps its record and shows it unavailable, restored
  # from that record, which is what lets it be removed. The suites' own integration below is never set up, so nothing provides it. Written as
  # the oldest records were, for Home Assistant to bring up to date, and only when there are none yet
  [ -f "${DATA}/config/.storage/core.entity_registry" ] || cat > "${DATA}/config/.storage/core.entity_registry" <<'EOF'
{
  "version": 1,
  "minor_version": 1,
  "key": "core.entity_registry",
  "data": {
    "entities": [
      {"entity_id": "sensor.suite_left_behind", "platform": "suite_custom", "unique_id": "suite_left_behind", "original_name": "Suite Left Behind"}
    ]
  }
}
EOF

  # an integration of the suites' own, as HACS installs one: its manifest says what only one not built in may, its version and where to report
  # a problem. It is never set up.
  mkdir -p "${DATA}/config/custom_components/suite_custom"
  echo '"""A pretend integration for the suites, never set up."""' > "${DATA}/config/custom_components/suite_custom/__init__.py"
  cat > "${DATA}/config/custom_components/suite_custom/manifest.json" <<'EOF'
{
  "domain": "suite_custom",
  "name": "Suite Custom",
  "codeowners": [],
  "documentation": "https://example.com/suite_custom",
  "import_executor": true,
  "iot_class": "local_polling",
  "issue_tracker": "https://example.com/suite_custom/issues",
  "requirements": [],
  "version": "1.2.3"
}
EOF
}

# older_blueprint writes a blueprint as Home Assistant wrote its own before selectors took filters, which a home set up then still has: what a
# selector picks is named on the selector itself. It is written once Home Assistant is running, since a blueprints folder there at its first start
# keeps it from copying in its own.
older_blueprint() {
  # through the container: the folder is Home Assistant's, which on Linux is root's
  home_exec sh -c 'mkdir -p /config/blueprints/automation/suite && cat > /config/blueprints/automation/suite/older_motion_light.yaml' <<'EOF'
blueprint:
  name: Suite Older Motion Light
  description: Turn a light on when motion is seen, written the older way.
  domain: automation
  input:
    motion_entity:
      name: Motion sensor
      selector:
        entity:
          domain: binary_sensor
          device_class: motion
    notify_device:
      name: Phone
      selector:
        device:
          integration: mobile_app
    light_target:
      name: Light
      selector:
        target:
          entity:
            domain: light
mode: restart
triggers:
  - trigger: state
    entity_id: !input motion_entity
    to: "on"
actions:
  - action: light.turn_on
    target: !input light_target
EOF
}

# broker_configuration writes the broker's: anyone on the containers' network may connect, which is only the Home Assistant and the suites.
broker_configuration() {
  mkdir -p "${DATA}/mqtt"
  printf 'listener 1883\nallow_anonymous true\npersistence false\n' > "${DATA}/mqtt/mosquitto.conf"
}

# esphome_configuration KEY writes the pretend ESPHome plug's: a relay and the status every ESPHome device has, on an encrypted connection.
esphome_configuration() {
  mkdir -p "${DATA}/esphome"
  cat > "${DATA}/esphome/${ESPHOME_NODE}.yaml" <<EOF
esphome:
  name: ${ESPHOME_NODE}
  friendly_name: Suite ESPHome Plug

host:
  mac_address: "02:00:00:00:00:01"

logger:

api:
  encryption:
    key: "$1"

switch:
  - platform: template
    name: Relay
    optimistic: true

binary_sensor:
  - platform: status
    name: Status
EOF
}

# wait_for WHAT TRIES COMMAND
wait_for() {
  local what=$1 tries=$2 cmd=$3
  log "waiting for ${what}"
  for _ in $(seq "$tries"); do
    if eval "$cmd" >/dev/null 2>&1; then return 0; fi
    sleep 2
  done
  echo "timed out waiting for ${what}" >&2
  home_logs | tail -40 >&2
  return 1
}

# field NAME reads one text field out of the JSON on stdin.
field() {
  python3 -c 'import json, sys; print(json.load(sys.stdin)[sys.argv[1]])' "$1"
}

# onboard answers what a new Home Assistant asks whoever opens it first: who its owner is, where it is, whether it may report home, and that
# no integration is to be set up. It prints an access token for the owner, good for half an hour.
onboard() {
  local client="${URL}/" code access
  code=$(curl -fsS -X POST "${URL}/api/onboarding/users" -H 'Content-Type: application/json' \
    -d "{\"client_id\":\"${client}\",\"name\":\"Suite Owner\",\"username\":\"${USERNAME}\",\"password\":\"${PASSWORD}\",\"language\":\"en\"}" | field auth_code)
  access=$(curl -fsS -X POST "${URL}/auth/token" -d "grant_type=authorization_code&code=${code}&client_id=${client}" | field access_token)

  curl -fsS -o /dev/null -X POST "${URL}/api/onboarding/core_config" -H "Authorization: Bearer ${access}" -H 'Content-Type: application/json' -d '{}'
  curl -fsS -o /dev/null -X POST "${URL}/api/onboarding/analytics" -H "Authorization: Bearer ${access}" -H 'Content-Type: application/json' -d '{}'
  curl -fsS -o /dev/null -X POST "${URL}/api/onboarding/integration" -H "Authorization: Bearer ${access}" -H 'Content-Type: application/json' \
    -d "{\"client_id\":\"${client}\",\"redirect_uri\":\"${client}\"}"

  echo "$access"
}

# long_lived_token ACCESS trades the owner's access token for a token that lasts the run and longer. Home Assistant only makes one over its
# socket, so it is asked from inside the container, with the Python and the aiohttp Home Assistant itself runs on.
long_lived_token() {
  home_exec env "ACCESS=$1" "TOKEN_NAME=${TOKEN_NAME}" "PORT=${INSIDE_PORT}" python3 - <<'EOF'
import asyncio, os, sys
import aiohttp


async def main():
    async with aiohttp.ClientSession() as session, session.ws_connect(f"http://127.0.0.1:{os.environ['PORT']}/api/websocket") as ws:
        await ws.receive_json()
        await ws.send_json({"type": "auth", "access_token": os.environ["ACCESS"]})
        if (await ws.receive_json())["type"] != "auth_ok":
            sys.exit("the owner's access token was refused")
        await ws.send_json({"id": 1, "type": "auth/long_lived_access_token", "client_name": os.environ["TOKEN_NAME"], "lifespan": 30})
        answer = await ws.receive_json()
        if not answer.get("success"):
            sys.exit(f"no long-lived token was made: {answer.get('error')}")
        print(answer["result"])


asyncio.run(main())
EOF
}

# logs prints what the containers wrote about themselves.
logs() {
  echo "==> docker logs ${NAME}" >&2
  docker logs "$NAME" 2>&1 | tail -80 >&2
  echo "==> docker logs ${BROKER}" >&2
  docker logs "$BROKER" 2>&1 | tail -20 >&2
  echo "==> docker logs ${ESPHOME}" >&2
  docker logs "$ESPHOME" 2>&1 | tail -20 >&2
  echo "==> docker logs ${ZIGBEE}" >&2
  docker logs "$ZIGBEE" 2>&1 | tail -20 >&2
}

up() {
  command -v docker >/dev/null || { echo "docker is required" >&2; exit 1; }
  command -v curl >/dev/null || { echo "curl is required" >&2; exit 1; }
  command -v python3 >/dev/null || { echo "python3 is required" >&2; exit 1; }

  down >/dev/null 2>&1 || true
  configuration
  broker_configuration
  local key
  key=$(python3 -c 'import base64, os; print(base64.b64encode(os.urandom(32)).decode())')
  esphome_configuration "$key"
  mkdir -p "${DATA}/zigbee"
  cp "$(dirname "$0")/pretend-radio.py" "${DATA}/zigbee/"

  docker network create "$NETWORK" >/dev/null

  # a folder removed and made again a moment ago is not always there yet for a container, on a Mac, and the broker would start without its file
  wait_for "the containers to see the configuration" 15 "docker run --rm -v '${DATA}:/data:ro' '${BROKER_IMAGE}' test -f /data/mqtt/mosquitto.conf -a -f /data/config/configuration.yaml -a -f /data/esphome/${ESPHOME_NODE}.yaml -a -f /data/zigbee/pretend-radio.py"

  log "building the pretend ESPHome plug with ${ESPHOME_IMAGE}"
  if ! docker run --rm -v "${DATA}/esphome:/config" "$ESPHOME_IMAGE" compile "/config/${ESPHOME_NODE}.yaml" > "${DATA}/esphome-build.log" 2>&1; then
    tail -40 "${DATA}/esphome-build.log" >&2
    exit 1
  fi

  log "starting ${BROKER_IMAGE} as ${BROKER} on ${BROKER_PORT}"
  docker run -d --name "$BROKER" --network "$NETWORK" -p "127.0.0.1:${BROKER_PORT}:1883" \
    -v "${DATA}/mqtt/mosquitto.conf:/mosquitto/config/mosquitto.conf:ro" "$BROKER_IMAGE" >/dev/null

  # reached by Home Assistant on the containers' own network only
  log "starting the pretend ESPHome plug as ${ESPHOME}"
  # the image's health check asks for ESPHome's own dashboard, which the plug does not run
  docker run -d --name "$ESPHOME" --network "$NETWORK" --no-healthcheck -v "${DATA}/esphome:/config:ro" \
    --entrypoint "/config/.esphome/build/${ESPHOME_NODE}/.pioenvs/${ESPHOME_NODE}/program" "$ESPHOME_IMAGE" >/dev/null

  # Home Assistant's own image has the Zigbee libraries the pretend radio speaks with, and nothing of it runs but the radio
  log "starting the pretend Zigbee radio as ${ZIGBEE}"
  docker run -d --name "$ZIGBEE" --network "$NETWORK" --no-healthcheck -v "${DATA}/zigbee:/radio:ro" --entrypoint python3 "$IMAGE" /radio/pretend-radio.py >/dev/null

  log "starting ${IMAGE} as ${NAME} on ${PORT}"
  docker run -d --name "$NAME" --network "$NETWORK" --hostname "$NAME" -p "127.0.0.1:${PORT}:8123" \
    -e "TZ=Etc/UTC" -v "${DATA}/config:/config" "$IMAGE" >/dev/null

  wait_for "Home Assistant to ask who its owner is" 90 "curl -fsS ${URL}/api/onboarding"

  local access token
  access=$(onboard)
  wait_for "Home Assistant to be running" 90 "curl -fsS -H 'Authorization: Bearer ${access}' ${URL}/api/config | grep -q '\"state\":\"RUNNING\"'"
  token=$(long_lived_token "$access")
  older_blueprint

  # consumed with eval "$(.scripts/testenv.sh up)"
  echo "export HOME_ASSISTANT_SERVER='${URL}'"
  echo "export HOME_ASSISTANT_TOKEN='${token}'"
  echo "export HOME_ASSISTANT_TEST_CONTAINER='${NAME}'"
  echo "export HOME_ASSISTANT_TEST_DATA='${DATA}'"
  # the owner, for the tests that log in as a person does
  echo "export HOME_ASSISTANT_TEST_USERNAME='${USERNAME}'"
  echo "export HOME_ASSISTANT_TEST_PASSWORD='${PASSWORD}'"
  # the broker: where the suites reach it, and where the Home Assistant does
  echo "export HOME_ASSISTANT_TEST_BROKER='127.0.0.1:${BROKER_PORT}'"
  echo "export HOME_ASSISTANT_TEST_BROKER_INSIDE='${BROKER}:1883'"
  # the pretend ESPHome plug: where Home Assistant reaches it, the key it takes, and its container, for a suite to stop and start it
  echo "export HOME_ASSISTANT_TEST_ESPHOME_INSIDE='${ESPHOME}:6053'"
  echo "export HOME_ASSISTANT_TEST_ESPHOME_KEY='${key}'"
  echo "export HOME_ASSISTANT_TEST_ESPHOME_CONTAINER='${ESPHOME}'"
  # the pretend Zigbee radio: where ZHA reaches it, and its container
  echo "export HOME_ASSISTANT_TEST_ZIGBEE_INSIDE='ws://${ZIGBEE}:6638'"
  echo "export HOME_ASSISTANT_TEST_ZIGBEE_CONTAINER='${ZIGBEE}'"
  # where Home Assistant reaches itself, to fetch a file it serves as it would one from the web
  echo "export HOME_ASSISTANT_TEST_INSIDE='http://127.0.0.1:${INSIDE_PORT}'"
}

down() {
  log "removing ${NAME}"
  docker rm -f "$NAME" "$BROKER" "$ESPHOME" "$ZIGBEE" >/dev/null 2>&1 || true
  docker network rm "$NETWORK" >/dev/null 2>&1 || true
  # Home Assistant writes its files as root, which a plain rm on Linux cannot remove
  if [ -d "$DATA" ]; then
    docker run --rm -v "${DATA}:/data" "$BROKER_IMAGE" sh -c 'rm -rf /data/config /data/mqtt /data/esphome /data/zigbee' >/dev/null 2>&1 || true
    rm -rf "$DATA" 2>/dev/null || true
  fi
}

# sourced by .scripts/haosenv.sh for its functions, which runs nothing
[ "${BASH_SOURCE[0]}" = "$0" ] || return 0

case "${1:-up}" in
  up) up ;;
  down) down ;;
  logs) logs ;;  # what the containers wrote about themselves, for a failing run
  *) echo "usage: $0 [up|down|logs]" >&2; exit 1 ;;
esac
