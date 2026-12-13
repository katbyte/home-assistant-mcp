#!/usr/bin/env bash
#
# Bring up a throwaway Home Assistant OS in a QEMU machine with an MQTT broker beside it, make its owner and a long-lived token, and print the
# environment the live test suites need: what .scripts/testenv.sh does for a container, with its functions and the same configuration.
#
#   eval "$(.scripts/haosenv.sh up)"   # start, export HOME_ASSISTANT_*
#   .scripts/haosenv.sh down           # stop the machine and the broker, and remove what this run made
#   .scripts/haosenv.sh logs           # what Home Assistant and the Supervisor wrote about themselves
#   .scripts/haosenv.sh prepare        # make the kept disk now, which up otherwise does on its first run
#   .scripts/haosenv.sh versions       # the OS, its kind and the Home Assistant release, which name the kept disk
#
# Home Assistant OS is what most homes run: Home Assistant with the Supervisor and an operating system of its own around it, which the
# container does not have. The first run downloads the OS, lets it install Home Assistant, pins that to the release the container runs, and
# keeps the disk. Each run after starts from a copy of it, in about a minute.
#
# The machine is the host's own kind: ARM on a Mac with Apple's hypervisor, x86 on Linux with KVM. Its two ports, Home Assistant's and the OS's
# own SSH, are on 127.0.0.1 only, and the SSH key is one made for these runs and kept beside the disk.

set -euo pipefail

: "${HOME_ASSISTANT_TEST_PORT:=18323}"
: "${HOME_ASSISTANT_TEST_CONTAINER:=home-assistant-mcp-haos}"
CACHE="${HOME_ASSISTANT_TEST_OS_CACHE:-${HOME}/.cache/home-assistant-mcp/haos}"
: "${HOME_ASSISTANT_TEST_DATA:=${CACHE}/run/${HOME_ASSISTANT_TEST_CONTAINER}}"
export HOME_ASSISTANT_TEST_PORT HOME_ASSISTANT_TEST_CONTAINER HOME_ASSISTANT_TEST_DATA

# shellcheck source=.scripts/testenv.sh
. "$(dirname "$0")/testenv.sh"

# pinned, with the checksum of each kind's download. To move to another release, set both and run prepare.
OS_VERSION="${HOME_ASSISTANT_TEST_OS_VERSION:-18.4}"
OS_SHA256_AARCH64="${HOME_ASSISTANT_TEST_OS_SHA256:-1616dd368542591f7b144fc4b21fae51c8d1d23b4545a5b3904011d11ed724a3}"
OS_SHA256_X86_64="${HOME_ASSISTANT_TEST_OS_SHA256:-756ec485b1b153099ca53e88a5eebd63a801d56b791afe5c6d63ef94a35dc02d}"
# the release the container runs
CORE_VERSION="${IMAGE##*:}"

SSH_PORT="${HOME_ASSISTANT_TEST_SSH_PORT:-$((PORT + 2))}"
CPUS="${HOME_ASSISTANT_TEST_OS_CPUS:-4}"
MEMORY="${HOME_ASSISTANT_TEST_OS_MEMORY:-4096}"
KEY="${CACHE}/id_ed25519"
# where Home Assistant keeps its configuration on the OS
CONFIG=/mnt/data/supervisor/homeassistant
# a Home Assistant the Supervisor runs listens on 80 since 2026.12, where one on its own listens on 8123
INSIDE_PORT=80
# where Home Assistant in the machine finds the broker, the one place its closed network reaches
BROKER_INSIDE=10.0.2.100:1883

# the pretend app the tools suite installs, runs and removes: its image is kept in a registry beside the machine, which the machine reaches
# over an SSH link as 127.0.0.1:5000, an address Docker pulls from without HTTPS. The app is offered in the Supervisor's folder of local apps.
REGISTRY_IMAGE="${HOME_ASSISTANT_TEST_REGISTRY_IMAGE:-registry:3.0.0}"
APP_BASE_IMAGE="${HOME_ASSISTANT_TEST_APP_BASE_IMAGE:-busybox:1.37.0}"
REGISTRY_PORT="${HOME_ASSISTANT_TEST_REGISTRY_PORT:-$((PORT + 3))}"
REGISTRY="${NAME}-registry"
REGISTRY_INSIDE=127.0.0.1:5000
APPS=/mnt/data/supervisor/apps/local
APP=tools_suite

# the File editor the file tools reach the configuration folder through: Home Assistant's own app, built here from the source it is released
# from, at a pinned commit, as the machine cannot fetch it, and offered beside the pretend app as configurator
FILE_EDITOR_VERSION="${HOME_ASSISTANT_TEST_FILE_EDITOR_VERSION:-6.3.1}"
FILE_EDITOR_COMMIT="${HOME_ASSISTANT_TEST_FILE_EDITOR_COMMIT:-c4e65fcb0b2c7e21dcd5c730092bdb6a50991b37}"
FILE_EDITOR=configurator

# machine picks the QEMU, download, firmware and acceleration for the host's kind.
machine() {
  case "$(uname -m)" in
    arm64 | aarch64) ARCH=aarch64 APP_ARCH=aarch64 QEMU=qemu-system-aarch64 MACHINE=virt SHA256=$OS_SHA256_AARCH64 FILE="haos_generic-aarch64-${OS_VERSION}.qcow2.xz" ;;
    x86_64 | amd64) ARCH=x86_64 APP_ARCH=amd64 QEMU=qemu-system-x86_64 MACHINE=q35 SHA256=$OS_SHA256_X86_64 FILE="haos_ova-${OS_VERSION}.qcow2.xz" ;;
    *) echo "no Home Assistant OS for a $(uname -m) host" >&2; exit 1 ;;
  esac
  command -v "$QEMU" >/dev/null || { echo "${QEMU} is required: brew install qemu, or apt-get install qemu-system" >&2; exit 1; }

  # the firmware QEMU brings, or the one Debian and Ubuntu package apart from it
  local share pair
  share="$(cd "$(dirname "$(command -v "$QEMU")")/../share/qemu" 2>/dev/null && pwd || true)"
  CODE="" VARS=""
  for pair in "${share}/edk2-${ARCH}-code.fd:${share}/edk2-arm-vars.fd" "${share}/edk2-${ARCH}-code.fd:${share}/edk2-i386-vars.fd" /usr/share/OVMF/OVMF_CODE_4M.fd:/usr/share/OVMF/OVMF_VARS_4M.fd /usr/share/OVMF/OVMF_CODE.fd:/usr/share/OVMF/OVMF_VARS.fd /usr/share/AAVMF/AAVMF_CODE.fd:/usr/share/AAVMF/AAVMF_VARS.fd; do
    if [ -f "${pair%%:*}" ] && [ -f "${pair#*:}" ]; then CODE=${pair%%:*} VARS=${pair#*:}; break; fi
  done
  [ -n "$CODE" ] || { echo "no UEFI firmware for ${QEMU} was found: apt-get install ovmf" >&2; exit 1; }

  if [ "$(uname -s)" = Darwin ]; then
    ACCEL=hvf CPU=host
  elif [ -w /dev/kvm ]; then
    ACCEL=kvm CPU=host
  else
    log "no KVM here, so the machine is emulated: slow"
    ACCEL=tcg CPU=max
  fi

  OS_DISK="${CACHE}/${OS_VERSION}-${ARCH}/os.qcow2"
  PREPARED="${CACHE}/${OS_VERSION}-${ARCH}/core-${CORE_VERSION}"
}

# vm runs a command line in the OS, as root, with stdin.
vm() { ssh -q -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR -o ConnectTimeout=5 -i "$KEY" -p "$SSH_PORT" root@127.0.0.1 "$*"; }

# in the OS, Home Assistant is the container named homeassistant, and the Supervisor's command line is in hassio_cli
home_exec() { vm "docker exec -i homeassistant $(printf '%q ' "$@")"; }
home_logs() { vm "docker logs homeassistant" 2>&1; }
ha() { vm "docker exec hassio_cli ha $(printf '%q ' "$@") --no-progress"; }

# ha_free runs a Supervisor command, again while it is refused for another of the Supervisor's jobs, such as installing Home Assistant, or
# because the Supervisor answers before it has finished starting.
ha_free() {
  local out
  for _ in $(seq 150); do
    if out=$(ha "$@" 2>&1); then return 0; fi
    case "$out" in *"Another job is running"* | *"System is not ready"*) sleep 2 ;; *) echo "$out" >&2; return 1 ;; esac
  done
  echo "$out" >&2
  return 1
}

# core_version prints the release of Home Assistant the Supervisor has installed: landingpage until it has.
core_version() { ha core info --raw-json | python3 -I -c 'import json, sys; print(json.load(sys.stdin)["data"]["version"])'; }

# boot DIR CONFIG-DRIVE [CLOSED] starts the machine on DIR's disk and firmware settings, writing its console to DIR/serial.log. The config
# drive folder is shown to the OS as a disk named CONFIG, which it reads an SSH key from. Closed, the machine reaches only the broker, as
# BROKER_INSIDE: open, what it looks for on the network goes out onto the one this computer is on, and finds the devices there.
boot() {
  local dir=$1 network="user,id=net0,hostfwd=tcp:127.0.0.1:${PORT}-:80,hostfwd=tcp:127.0.0.1:${SSH_PORT}-:22222"
  local drive=(-blockdev "driver=vvfat,node-name=config,dir=$2,label=CONFIG,read-only=on" -device "virtio-blk-pci,drive=config")
  [ -z "${3:-}" ] || network="${network},restrict=on,guestfwd=tcp:${BROKER_INSIDE}-cmd:nc 127.0.0.1 ${BROKER_PORT}"

  "$QEMU" -name "$NAME" -machine "$MACHINE" -accel "$ACCEL" -cpu "$CPU" -smp "$CPUS" -m "$MEMORY" -drive "if=pflash,format=raw,readonly=on,file=${CODE}" -drive "if=pflash,format=raw,file=${dir}/vars.fd" -drive "if=virtio,format=qcow2,discard=unmap,detect-zeroes=unmap,file=${dir}/disk.qcow2" "${drive[@]}" -netdev "$network" -device virtio-net-pci,netdev=net0 -display none -serial "file:${dir}/serial.log" -daemonize -pidfile "${dir}/qemu.pid"
}

# stop DIR [ASK] stops the machine started on DIR. Asked, the OS shuts down first so its disk is written out; a run's disk is thrown away, so
# it is not asked.
stop() {
  local pid
  pid=$(cat "$1/qemu.pid" 2>/dev/null) || return 0
  [ -z "${2:-}" ] || vm 'systemctl poweroff' >/dev/null 2>&1 || true
  [ -n "${2:-}" ] || kill "$pid" 2>/dev/null || true

  for _ in $(seq 60); do kill -0 "$pid" 2>/dev/null || return 0; sleep 2; done
  kill -9 "$pid" 2>/dev/null || true
}

# os_disk downloads the OS, checks it is the one pinned, and unpacks it.
os_disk() {
  [ -f "$OS_DISK" ] && return
  local dir sum
  dir=$(dirname "$OS_DISK")
  mkdir -p "$dir"

  log "downloading Home Assistant OS ${OS_VERSION} for ${ARCH}"
  curl -fsSL --retry 3 -o "${dir}/${FILE}" "https://github.com/home-assistant/operating-system/releases/download/${OS_VERSION}/${FILE}"
  sum=$(python3 -I -c 'import hashlib, sys; print(hashlib.file_digest(open(sys.argv[1], "rb"), "sha256").hexdigest())' "${dir}/${FILE}")
  [ "$sum" = "$SHA256" ] || { echo "${FILE} is not the one pinned: its sha256 is ${sum}" >&2; rm -f "${dir}/${FILE}"; exit 1; }

  python3 -I -c 'import lzma, shutil, sys; shutil.copyfileobj(lzma.open(sys.argv[1]), open(sys.argv[2], "wb"), 1 << 24)' "${dir}/${FILE}" "${OS_DISK}.part"
  mv "${OS_DISK}.part" "$OS_DISK"
  rm -f "${dir}/${FILE}"
}

# lock keeps two runs from making the kept disk at once; one left by a run that died is taken over.
lock() {
  local lock="${CACHE}/making.lock"
  mkdir -p "$CACHE"
  until mkdir "$lock" 2>/dev/null; do
    if [ -f "${lock}/pid" ] && ! kill -0 "$(cat "${lock}/pid")" 2>/dev/null; then rm -rf "$lock"; continue; fi
    sleep 5
  done
  echo $$ > "${lock}/pid"
  LOCKED=$lock
}

# key makes the SSH key for these runs, and the folder shown to the OS as its CONFIG disk at each boot, which is how it takes the key: one
# taken at the first boot is not kept for the next.
key() {
  [ -f "$KEY" ] || ssh-keygen -q -t ed25519 -N "" -C home-assistant-mcp-haos -f "$KEY"
  mkdir -p "${CACHE}/config-drive"
  cp "${KEY}.pub" "${CACHE}/config-drive/authorized_keys"
}

# prepare makes the kept disk, once, however many runs ask for it at a time.
prepare() {
  [ -f "${PREPARED}/disk.qcow2" ] && return
  lock
  [ -f "${PREPARED}/disk.qcow2" ] || make_disk
  rm -rf "$LOCKED"
  LOCKED=""
}

# make_disk makes the kept disk: the OS with Home Assistant installed and pinned, its configuration empty, and set not to start it, so each
# run starts it once the suites' configuration is in place.
make_disk() {
  os_disk
  key

  MAKING="${PREPARED}.making"
  rm -rf "$MAKING"
  mkdir -p "$MAKING"
  qemu-img create -q -f qcow2 -b "$OS_DISK" -F qcow2 "${MAKING}/disk.qcow2"
  cp "$VARS" "${MAKING}/vars.fd"

  log "starting Home Assistant OS ${OS_VERSION} for the first time: it installs Home Assistant, which takes a few minutes"
  boot "$MAKING" "${CACHE}/config-drive"
  wait_for "Home Assistant OS to start" 90 "vm true"
  # Home Assistant starts without what looks for devices on the network, which this machine's network is open to
  vm "mkdir -p ${CONFIG} && printf 'homeassistant:\\n' > ${CONFIG}/configuration.yaml"
  wait_for "the Supervisor to install Home Assistant" 450 "core_version | grep -qv landingpage"

  if [ "$(core_version)" != "$CORE_VERSION" ]; then
    log "pinning Home Assistant to ${CORE_VERSION}"
    # the command line can give up waiting before a slow download is done, and the Supervisor carries on
    ha_free core update --version "$CORE_VERSION" || true
    wait_for "Home Assistant ${CORE_VERSION}" 300 "[ \"\$(core_version)\" = '${CORE_VERSION}' ]"
  fi

  # what each run starts from: the same Supervisor every time, Home Assistant stopped, and its configuration empty
  ha_free supervisor options --auto-update=false
  ha_free core options --boot=false
  ha_free core stop
  vm "rm -rf ${CONFIG}/* ${CONFIG}/.[!.]*"
  # what the OS freed, such as the release it installed first, is handed back so the kept disk holds only what is used
  vm 'fstrim -a' >/dev/null 2>&1 || true
  stop "$MAKING" ask
  qemu-img convert -O qcow2 -B "$OS_DISK" -F qcow2 "${MAKING}/disk.qcow2" "${MAKING}/kept.qcow2"

  mkdir -p "$PREPARED"
  mv "${MAKING}/kept.qcow2" "${PREPARED}/disk.qcow2"
  rm -rf "$MAKING"
  MAKING=""
}

# app starts the registry with the pretend app's image in it, links the machine to it, and offers the app in the Supervisor's local folder,
# with the File editor beside it. The app prints its options when it starts, so a test reads them back in its log, and serves a page of its
# own, which opens inside Home Assistant: a line of text, and at cgi-bin/echo a line saying which way it was asked, whichever that is.
app() {
  local tag="127.0.0.1:${REGISTRY_PORT}/tools-suite/${APP_ARCH}-app:1.0.0" build="${DATA}/app"
  log "starting ${REGISTRY_IMAGE} as ${REGISTRY} on ${REGISTRY_PORT}, with the tools suite's app in it"
  docker run -d --name "$REGISTRY" -p "127.0.0.1:${REGISTRY_PORT}:5000" "$REGISTRY_IMAGE" >/dev/null

  mkdir -p "${build}/www/cgi-bin"
  echo "tools suite app page" > "${build}/www/index.html"
  cat > "${build}/www/cgi-bin/echo" <<'EOF'
#!/bin/sh
printf 'Content-Type: text/plain\r\n\r\n'
echo "tools suite app page answered ${REQUEST_METHOD}"
EOF
  chmod +x "${build}/www/cgi-bin/echo"
  cat > "${build}/Dockerfile" <<EOF
FROM ${APP_BASE_IMAGE}
COPY www /www
CMD ["/bin/sh", "-c", "httpd -p 8099 -h /www; echo tools suite app started; cat /data/options.json; echo; trap 'echo tools suite app stopped; exit 0' TERM; sleep 2147483647 & wait"]
EOF
  docker build -q -t "$tag" "$build" >/dev/null
  wait_for "the registry" 15 "curl -fsS http://127.0.0.1:${REGISTRY_PORT}/v2/"
  docker push -q "$tag" >/dev/null
  docker rmi "$tag" >/dev/null

  # the link lasts until down stops it; its output is let go, or eval "$(.scripts/haosenv.sh up)" would wait on it
  ssh -N -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR -o ExitOnForwardFailure=yes -o ServerAliveInterval=15 -i "$KEY" -p "$SSH_PORT" -R "${REGISTRY_INSIDE}:127.0.0.1:${REGISTRY_PORT}" root@127.0.0.1 </dev/null >/dev/null 2>&1 &
  echo $! > "${DATA}/link.pid"
  wait_for "the machine to reach the registry" 15 "vm curl -fsS http://${REGISTRY_INSIDE}/v2/"

  vm "mkdir -p ${APPS}/${APP} && cat > ${APPS}/${APP}/config.yaml" <<EOF
name: Tools Suite App
version: "1.0.0"
slug: ${APP}
description: A pretend app the tools suite installs, runs and removes
arch: [${APP_ARCH}]
image: ${REGISTRY_INSIDE}/tools-suite/{arch}-app
init: false
startup: application
boot: manual
ingress: true
ingress_port: 8099
ports:
  8080/tcp: 8080
ports_description:
  8080/tcp: Nothing listens here
options:
  greeting: hello
  loud: false
schema:
  greeting: str
  loud: bool
  name: str?
EOF
  file_editor
  ha_free store reload
}

# file_editor builds the File editor app from its source at the pinned commit, both kept for later runs, puts the image in the registry and
# offers the app in the Supervisor's local folder with its own settings, all but where its image is pulled from.
file_editor() {
  local source="${CACHE}/file-editor-${FILE_EDITOR_COMMIT}" kept="home-assistant-mcp-test/${FILE_EDITOR}:${FILE_EDITOR_VERSION}"
  local tag="127.0.0.1:${REGISTRY_PORT}/tools-suite/${APP_ARCH}-${FILE_EDITOR}:${FILE_EDITOR_VERSION}"
  if [ ! -d "$source" ]; then
    log "fetching the File editor ${FILE_EDITOR_VERSION}"
    rm -rf "${source}.part"
    git -c advice.detachedHead=false clone -q --depth 1 --branch "$FILE_EDITOR_VERSION" https://github.com/home-assistant/app-configurator.git "${source}.part"
    [ "$(git -C "${source}.part" rev-parse HEAD)" = "$FILE_EDITOR_COMMIT" ] || { echo "the File editor's ${FILE_EDITOR_VERSION} is not the commit pinned, ${FILE_EDITOR_COMMIT}" >&2; exit 1; }
    mv "${source}.part" "$source"
  fi
  if ! docker image inspect "$kept" >/dev/null 2>&1; then
    log "building the File editor ${FILE_EDITOR_VERSION}"
    docker build -q -t "$kept" "${source}/configurator" >/dev/null
  fi
  docker tag "$kept" "$tag"
  docker push -q "$tag" >/dev/null
  docker rmi "$tag" >/dev/null

  # its source says version dev, which its release stamps
  sed -e "s#^image: .*#image: ${REGISTRY_INSIDE}/tools-suite/{arch}-${FILE_EDITOR}#" -e "s#^version: .*#version: \"${FILE_EDITOR_VERSION}\"#" "${source}/configurator/config.yaml" | vm "mkdir -p ${APPS}/${FILE_EDITOR} && cat > ${APPS}/${FILE_EDITOR}/config.yaml"
}

# cleanup stops a machine left making the kept disk, and lets go of the lock, however a run ends.
cleanup() {
  if [ -n "${MAKING:-}" ]; then
    stop "$MAKING"
    rm -rf "$MAKING"
  fi
  [ -z "${LOCKED:-}" ] || rm -rf "$LOCKED"
}
trap cleanup EXIT

logs() {
  echo "==> Home Assistant" >&2
  home_logs | tail -80 >&2 || true
  echo "==> the Supervisor" >&2
  vm 'docker logs hassio_supervisor' 2>&1 | sed 's/\x1b\[[0-9;]*m//g' | tail -40 >&2 || true
  echo "==> the machine's console" >&2
  tail -20 "${DATA}/serial.log" >&2 2>/dev/null || true
  echo "==> docker logs ${BROKER}" >&2
  docker logs "$BROKER" 2>&1 | tail -20 >&2 || true
}

up() {
  local tool
  for tool in qemu-img ssh ssh-keygen curl python3 docker git; do
    command -v "$tool" >/dev/null || { echo "${tool} is required" >&2; exit 1; }
  done

  down >/dev/null 2>&1 || true
  machine
  prepare

  configuration
  broker_configuration
  wait_for "the broker's container to see its configuration" 15 "docker run --rm -v '${DATA}:/data:ro' '${BROKER_IMAGE}' test -f /data/mqtt/mosquitto.conf"
  log "starting ${BROKER_IMAGE} as ${BROKER} on ${BROKER_PORT}"
  docker run -d --name "$BROKER" -p "127.0.0.1:${BROKER_PORT}:1883" -v "${DATA}/mqtt/mosquitto.conf:/mosquitto/config/mosquitto.conf:ro" "$BROKER_IMAGE" >/dev/null

  log "starting Home Assistant OS ${OS_VERSION} with Home Assistant ${CORE_VERSION} on ${PORT}"
  qemu-img create -q -f qcow2 -b "${PREPARED}/disk.qcow2" -F qcow2 "${DATA}/disk.qcow2"
  # the firmware's settings start new each run, as they did when the disk was made: the ones kept then name the disk by a slot it no longer has
  cp "$VARS" "${DATA}/vars.fd"
  key
  boot "$DATA" "${CACHE}/config-drive" closed
  wait_for "Home Assistant OS to start" 90 "vm true"
  wait_for "the Supervisor" 90 "ha core info --raw-json"

  # the suites' configuration, in place before Home Assistant first starts, as the container has it
  tar --no-xattrs -C "${DATA}/config" -cf - . | vm "tar -C ${CONFIG} -xf - && chown -R root:root ${CONFIG}"
  ha_free core start
  # the kept disk leaves Home Assistant stopped at boot, until the configuration is in place; this run's starts it, as the tool suite
  # restarts the machine last
  ha_free core options --boot=true
  wait_for "Home Assistant to ask who its owner is" 90 "curl -fsS ${URL}/api/onboarding"

  local access token
  access=$(onboard)
  wait_for "Home Assistant to be running" 90 "curl -fsS -H 'Authorization: Bearer ${access}' ${URL}/api/config | grep -q '\"state\":\"RUNNING\"'"
  token=$(long_lived_token "$access")
  older_blueprint
  app

  # consumed with eval "$(.scripts/haosenv.sh up)", as .scripts/testenv.sh's are
  echo "export HOME_ASSISTANT_SERVER='${URL}'"
  echo "export HOME_ASSISTANT_TOKEN='${token}'"
  echo "export HOME_ASSISTANT_TEST_CONTAINER='${NAME}'"
  echo "export HOME_ASSISTANT_TEST_DATA='${DATA}'"
  echo "export HOME_ASSISTANT_TEST_USERNAME='${USERNAME}'"
  echo "export HOME_ASSISTANT_TEST_PASSWORD='${PASSWORD}'"
  # the machine reaches the host, and the broker published on it, at QEMU's address for it
  echo "export HOME_ASSISTANT_TEST_BROKER='127.0.0.1:${BROKER_PORT}'"
  echo "export HOME_ASSISTANT_TEST_BROKER_INSIDE='${BROKER_INSIDE}'"
  echo "export HOME_ASSISTANT_TEST_INSIDE='http://127.0.0.1:${INSIDE_PORT}'"
  echo "export HOME_ASSISTANT_TEST_OFFLINE='the machine Home Assistant OS runs in reaches only the broker and the registry'"
  echo "export HOME_ASSISTANT_TEST_APP='local_${APP}'"
  echo "export HOME_ASSISTANT_TEST_FILE_EDITOR='local_${FILE_EDITOR}'"
}

down() {
  log "removing ${NAME}"
  [ ! -f "${DATA}/link.pid" ] || kill "$(cat "${DATA}/link.pid")" 2>/dev/null || true
  stop "$DATA"
  docker rm -f "$BROKER" "$REGISTRY" >/dev/null 2>&1 || true
  rm -rf "$DATA"
}

case "${1:-up}" in
  up) up ;;
  down) down ;;
  logs) logs ;;
  prepare) machine; prepare ;;
  versions) machine; echo "${OS_VERSION}-${ARCH}-${CORE_VERSION}" ;;
  *) echo "usage: $0 [up|down|logs|prepare|versions]" >&2; exit 1 ;;
esac
