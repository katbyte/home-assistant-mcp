"""A pretend Zigbee radio for the test suites, with three pretend devices on its network.

ZHA reaches it as a Ziggurat radio, over a WebSocket. Once ZHA lets devices join, they do, and answer what ZHA asks them: a plug with a good
signal, a sensor with a weak one that reaches the network through the plug, and a remote that sleeps half a minute after it joins and is never
heard again, so it goes quiet. The plug and the sensor report every few seconds, and the radio and the plug say who they hear. It runs in Home Assistant's own image, whose zigpy and zigpy-ziggurat encode every frame as ZHA reads
them.

    python3 pretend-radio.py [PORT] [-v]
"""

import asyncio
from dataclasses import dataclass, field
import logging
import sys
import time
from typing import Any

from aiohttp import WSMsgType, web
import zigpy.types as t
from zigpy.zcl import Cluster
import zigpy.zdo.types as zdo_t
from zigpy_ziggurat.zigbee import protocol as p

PORT = int(next((a for a in sys.argv[1:] if a.isdigit()), "6638"))
VERSION = "pretend 1.0.0"
COORDINATOR = t.EUI64.convert("00:12:4b:00:00:00:00:01")
MANUFACTURER = "Tools Suite"
# how often the devices that report do, in seconds
REPORT_EVERY = 10

# the ZCL frame control bits this radio's devices use, and the statuses they answer with
GENERAL, SPECIFIC, FROM_SERVER, NO_DEFAULT_RESPONSE, MANUFACTURER_SPECIFIC = 0x00, 0x01, 0x08, 0x10, 0x04
SUCCESS, UNSUPPORTED_ATTRIBUTE, UNSUPPORTED_GENERAL, UNSUPPORTED_SPECIFIC = 0x00, 0x86, 0x82, 0x81

log = logging.getLogger("pretend-radio")


def basic(model: str, power_source: int) -> dict[int, Any]:
    """The Basic cluster every device has: its maker, model, firmware and what powers it (1 mains, 3 battery)."""
    return {0x0000: 3, 0x0004: MANUFACTURER, 0x0005: model, 0x0007: power_source, 0x4000: "1.0.0"}


@dataclass
class Device:
    """One pretend device: its addresses, what it is, the clusters and values it answers with, how well it is heard, and what it reports."""

    model: str
    ieee: t.EUI64
    nwk: t.NWK
    router: bool
    device_type: int
    clusters: list[int]
    attributes: dict[int, dict[int, Any]]
    lqi: int
    rssi: int
    reports: list[tuple[int, int]]
    outputs: list[int] = field(default_factory=lambda: [0x0019])
    # how long it answers after it joins, in seconds, as a sleepy device stays awake while it is set up; None is for ever
    awake: float | None = None
    # the device it reaches the network through, the radio itself unless set
    parent: t.NWK = field(default_factory=lambda: t.NWK(0x0000))
    joined: float | None = None
    tsn: int = 0

    def asleep(self) -> bool:
        return self.joined is not None and self.awake is not None and time.monotonic() - self.joined > self.awake

    def node_descriptor(self) -> zdo_t.NodeDescriptor:
        flags = zdo_t.NodeDescriptor.MACCapabilityFlags.AllocateAddress
        if self.router:
            flags |= (
                zdo_t.NodeDescriptor.MACCapabilityFlags.FullFunctionDevice
                | zdo_t.NodeDescriptor.MACCapabilityFlags.MainsPowered
                | zdo_t.NodeDescriptor.MACCapabilityFlags.RxOnWhenIdle
            )

        return zdo_t.NodeDescriptor(
            logical_type=zdo_t.LogicalType.Router if self.router else zdo_t.LogicalType.EndDevice,
            complex_descriptor_available=0,
            user_descriptor_available=0,
            reserved=0,
            aps_flags=0,
            frequency_band=zdo_t.NodeDescriptor.FrequencyBand.Freq2400MHz,
            mac_capability_flags=flags,
            manufacturer_code=0x1234,
            maximum_buffer_size=82,
            maximum_incoming_transfer_size=82,
            server_mask=0x2C00,
            maximum_outgoing_transfer_size=82,
            descriptor_capability_field=zdo_t.NodeDescriptor.DescriptorCapability.NONE,
        )

    def next_tsn(self) -> int:
        self.tsn = (self.tsn + 1) % 256
        return self.tsn


DEVICES = [
    Device(
        model="Pretend Plug",
        ieee=t.EUI64.convert("00:12:4b:00:00:00:01:01"),
        nwk=t.NWK(0x1001),
        router=True,
        device_type=0x0051,
        clusters=[0x0000, 0x0003, 0x0004, 0x0005, 0x0006],
        attributes={0x0000: basic("Pretend Plug", 1), 0x0006: {0x0000: True}},
        lqi=220,
        rssi=-45,
        reports=[(0x0006, 0x0000)],
    ),
    Device(
        model="Pretend Sensor",
        ieee=t.EUI64.convert("00:12:4b:00:00:00:01:02"),
        nwk=t.NWK(0x1002),
        router=False,
        device_type=0x0302,
        clusters=[0x0000, 0x0001, 0x0003, 0x0402],
        attributes={0x0000: basic("Pretend Sensor", 3), 0x0001: {0x0020: 29, 0x0021: 140}, 0x0402: {0x0000: 2150}},
        lqi=35,
        rssi=-89,
        reports=[(0x0402, 0x0000), (0x0001, 0x0021)],
        parent=t.NWK(0x1001),
    ),
    Device(
        model="Pretend Remote",
        ieee=t.EUI64.convert("00:12:4b:00:00:00:01:03"),
        nwk=t.NWK(0x1003),
        router=False,
        device_type=0x0006,
        clusters=[0x0000, 0x0001, 0x0003],
        outputs=[0x0006, 0x0019],
        attributes={0x0000: basic("Pretend Remote", 3), 0x0001: {0x0020: 30, 0x0021: 180}},
        lqi=150,
        rssi=-70,
        reports=[],
        awake=30,
    ),
]


def zdo(cluster: int, tsn: int, *args: Any) -> bytes:
    """A ZDO frame: its sequence number, then each argument as the command's own types write it."""
    _, types = zdo_t.CLUSTERS[cluster]
    return t.uint8_t(tsn).serialize() + b"".join(kind(arg).serialize() for kind, arg in zip(types, args, strict=False))


def zdo_args(cluster: int, data: bytes) -> tuple[int, list[Any]]:
    """A ZDO frame's sequence number and arguments."""
    tsn, data = t.uint8_t.deserialize(data)
    args = []
    for kind in zdo_t.CLUSTERS[cluster][1]:
        arg, data = kind.deserialize(data)
        args.append(arg)

    return tsn, args


def value(cluster: int, attribute: int, raw: Any) -> bytes:
    """An attribute's type and value, as the ZCL writes them."""
    definition = Cluster._registry[cluster].attributes[attribute]
    return bytes([definition.zcl_type]) + definition.type(raw).serialize()


def zcl(control: int, tsn: int, command: int, payload: bytes) -> bytes:
    return bytes([control, tsn, command]) + payload


class Radio:
    """The radio: the network ZHA gives it, whether it is started, and the one connection it answers."""

    def __init__(self) -> None:
        self.state: p.NetworkState | None = None
        self.started = False
        self.ws: web.WebSocketResponse | None = None
        self.devices = {d.nwk: d for d in DEVICES}

    async def connected(self, request: web.Request) -> web.WebSocketResponse:
        ws = web.WebSocketResponse()
        await ws.prepare(request)
        self.ws = ws
        log.info("ZHA connected")

        hello = p.Hello(protocol_version=t.uint8_t(p.PROTOCOL_VERSION), configured=t.Bool(self.state is not None))
        await ws.send_bytes(p.encode_reply(p.FrameType.NOTIFICATION, p.NotificationCommand.HELLO, 0, hello.serialize()))
        async for msg in ws:
            if msg.type == WSMsgType.BINARY:
                try:
                    await self.request(ws, msg.data)
                except Exception:
                    log.exception("answering %r", msg.data)

        if self.ws is ws:
            self.ws = None
        log.info("ZHA went away")

        return ws

    async def notify(self, command: p.NotificationCommand, payload: t.Struct, request_id: int = 0) -> None:
        if self.ws is not None and not self.ws.closed:
            await self.ws.send_bytes(p.encode_reply(p.FrameType.NOTIFICATION, command, request_id, payload.serialize()))

    async def request(self, ws: web.WebSocketResponse, frame: bytes) -> None:
        header, body = p.Header.deserialize(frame)
        command = p.RequestCommand(header.command)
        req, _ = p.REQUESTS[command].deserialize(body)
        rid = int(header.request_id)

        async def reply(status: p.Status = p.Status.OK, payload: t.Struct | None = None) -> None:
            data = bytes([status]) + (payload.serialize() if payload is not None else b"")
            await ws.send_bytes(p.encode_reply(p.FrameType.RESPONSE, command, rid, data))

        async def event(item: t.Struct) -> None:
            await ws.send_bytes(p.encode_reply(p.FrameType.EVENT, command, rid, item.serialize()))

        match command:
            case p.RequestCommand.GET_FIRMWARE_INFO:
                await reply(payload=p.FirmwareInfo(protocol_version=t.uint8_t(p.PROTOCOL_VERSION), version=t.LongCharacterString(VERSION)))
            case p.RequestCommand.GET_HW_ADDRESS:
                await reply(payload=p.HwAddress(ieee=COORDINATOR))
            case p.RequestCommand.CONFIGURE:
                self.state = req.state
                await reply()
            case p.RequestCommand.GET_NETWORK_INFO:
                if self.state is None:
                    await reply(p.Status.NOT_CONFIGURED)
                else:
                    await reply(payload=p.NetworkInfo(state=self.state, key_count=t.uint16_t(0), started=t.Bool(self.started)))
            case p.RequestCommand.START_NETWORK:
                self.started = True
                await reply()
            case p.RequestCommand.SHUTDOWN:
                self.state, self.started = None, False
                await reply()
            case p.RequestCommand.SCAN_KEY_TABLE | p.RequestCommand.SCAN_CHILDREN | p.RequestCommand.SCAN_ADDRESS_CACHE | p.RequestCommand.SCAN_ROUTE_TABLE:
                await reply(payload=p.ScanCount(count=t.uint16_t(0)))
            case p.RequestCommand.ENERGY_SCAN:
                for channel in req.channels:
                    await event(p.EnergyResult(channel=t.uint8_t(channel), rssi=t.int8s(-90 + channel % 5)))
                await reply()
            case p.RequestCommand.SET_CHANNEL:
                if self.state is not None:
                    self.state = self.state.replace(channel=req.channel)
                await reply()
            case p.RequestCommand.SET_NWK_UPDATE_ID:
                if self.state is not None:
                    self.state = self.state.replace(nwk_update_id=req.nwk_update_id)
                await reply()
            case p.RequestCommand.PERMIT_JOINS:
                await reply()
                # the radio alone letting devices join, which only those that reach the network through it hear
                if req.duration > 0:
                    asyncio.get_running_loop().create_task(self.join(0x0000))
            case p.RequestCommand.CANCEL_REQUEST:
                await reply(payload=p.CancelResult(cancelled=t.Bool(False)))
            case p.RequestCommand.SEND_UNICAST:
                await reply()
                await self.unicast(req, rid)
            case p.RequestCommand.SEND_BROADCAST | p.RequestCommand.SEND_GROUPCAST:
                await reply()
                await self.notify(p.NotificationCommand.BROADCAST_CONFIRM, p.BroadcastConfirm(status=p.SendStatus.SUCCESS), rid)
                # a broadcast opening the network to joins is ZHA letting devices join
                if command == p.RequestCommand.SEND_BROADCAST and req.profile_id == 0 and req.cluster_id == 0x0036 and bytes(req.asdu)[1] > 0:
                    asyncio.get_running_loop().create_task(self.join())
            case p.RequestCommand.NETWORK_SCAN:
                await reply()
            case p.RequestCommand.PACKET_CAPTURE | p.RequestCommand.PACKET_CAPTURE_CHANNEL | p.RequestCommand.SEND_GPDF:
                await reply(p.Status.UNKNOWN_COMMAND)
            case _:
                # a reset, loading what the radio knew, a key or a tunable: taken as asked
                await reply()

    async def join(self, through: int | None = None) -> None:
        """Each device not yet on the network joins it and announces itself, as one does when ZHA lets devices join: only those that reach
        the network through the device given, when one is."""
        for d in self.devices.values():
            if d.joined is not None or (through is not None and int(d.parent) != through):
                continue
            await asyncio.sleep(1)
            # ZHA lets devices join in two ways at once, so another join may have taken this one while this waited
            if d.joined is not None:
                continue
            d.joined = time.monotonic()
            log.info("%s joins", d.model)
            device_type = p.ChildDeviceType.ROUTER if d.router else p.ChildDeviceType.END_DEVICE
            joined = p.DeviceJoined(nwk=d.nwk, ieee=d.ieee, parent=d.parent, rx_on_when_idle=t.uint1_t(d.router), device_type=device_type, reserved=t.uint5_t(0))
            await self.notify(p.NotificationCommand.DEVICE_JOINED, joined)
            capability = int(d.node_descriptor().mac_capability_flags)
            await self.received(d, 0x0000, 0x0013, 0, 0, zdo(0x0013, d.next_tsn(), d.nwk, d.ieee, capability), destination=0xFFFD)

    async def received(self, d: Device, profile: int, cluster: int, src_ep: int, dst_ep: int, data: bytes, destination: int = 0x0000) -> None:
        """A frame from a device, heard as well as that device is."""
        frame = p.ReceivedAps(
            source=d.nwk,
            destination=t.NWK(destination),
            has_group=t.uint1_t(0),
            aps_encrypted=t.uint1_t(0),
            reserved=t.uint6_t(0),
            group=t.uint16_t(0),
            profile_id=t.uint16_t(profile),
            cluster_id=t.uint16_t(cluster),
            src_ep=t.uint8_t(src_ep),
            dst_ep=t.uint8_t(dst_ep),
            lqi=t.uint8_t(d.lqi),
            rssi=t.int8s(d.rssi),
            data=t.LongOctetString(data),
        )
        await self.notify(p.NotificationCommand.RECEIVED_APS, frame)

    async def unicast(self, req: p.SendUnicast, rid: int) -> None:
        """Delivers a frame to a device, which answers it; one not on the network is never reached."""
        d = self.devices.get(int(req.destination))
        if d is None and req.has_eui64:
            d = next((d for d in self.devices.values() if d.ieee == req.destination_eui64), None)

        asdu = bytes(req.asdu)
        log.debug("to %s: profile %04x cluster %04x %s", req.destination, req.profile_id, req.cluster_id, asdu.hex())
        # ZHA asking the coordinator itself who its neighbours are
        if int(req.destination) == 0x0000 and req.profile_id == 0 and req.cluster_id in (0x0031, 0x0032):
            await self.notify(p.NotificationCommand.SEND_CONFIRM, p.SendConfirm(status=p.SendStatus.SUCCESS), rid)
            if req.aps_ack:
                await self.notify(p.NotificationCommand.APS_ACK_CONFIRM, p.ApsAckConfirm(status=p.SendStatus.SUCCESS), rid)
            await self.coordinator_zdo(req.cluster_id, asdu)
            return

        if d is None or d.joined is None:
            await self.notify(p.NotificationCommand.SEND_CONFIRM, p.SendConfirm(status=p.SendStatus.NWK_NO_ACK), rid)
            return
        # asleep, it never wakes to collect what is held for it
        if d.asleep():
            await self.notify(p.NotificationCommand.SEND_CONFIRM, p.SendConfirm(status=p.SendStatus.INDIRECT_EXPIRED), rid)
            return

        await self.notify(p.NotificationCommand.SEND_CONFIRM, p.SendConfirm(status=p.SendStatus.SUCCESS), rid)
        if req.aps_ack:
            await self.notify(p.NotificationCommand.APS_ACK_CONFIRM, p.ApsAckConfirm(status=p.SendStatus.SUCCESS), rid)

        if req.profile_id == 0x0000:
            await self.device_zdo(d, req.cluster_id, asdu)
        else:
            await self.device_zcl(d, int(req.profile_id), int(req.cluster_id), int(req.src_ep), int(req.dst_ep), asdu)

    def neighbour(self, d: Device, relationship: zdo_t.Neighbor.Relationship) -> zdo_t.Neighbor:
        assert self.state is not None
        return zdo_t.Neighbor(
            extended_pan_id=self.state.extended_pan_id,
            ieee=d.ieee,
            nwk=d.nwk,
            device_type=zdo_t.Neighbor.DeviceType.Router if d.router else zdo_t.Neighbor.DeviceType.EndDevice,
            rx_on_when_idle=zdo_t.Neighbor.RxOnWhenIdle.On if d.router else zdo_t.Neighbor.RxOnWhenIdle.Off,
            relationship=relationship,
            reserved1=0,
            permit_joining=zdo_t.Neighbor.PermitJoins.NotAccepting,
            reserved2=0,
            depth=1 if int(d.parent) == 0x0000 else 2,
            lqi=d.lqi,
        )

    def children(self, parent: int) -> list[zdo_t.Neighbor]:
        """The devices that joined through a device, as its neighbours."""
        return [self.neighbour(d, zdo_t.Neighbor.Relationship.Child) for d in self.devices.values() if d.joined is not None and int(d.parent) == parent]

    async def coordinator_zdo(self, cluster: int, asdu: bytes) -> None:
        """The coordinator's own neighbours, the devices that joined through it, and its way to each device that joined through another."""
        tsn, _ = zdo_args(cluster, asdu)
        if cluster == 0x0031:
            neighbours = self.children(0x0000) if self.state is not None else []
            answer = zdo(0x8031, tsn, zdo_t.Status.SUCCESS, zdo_t.Neighbors(Entries=len(neighbours), StartIndex=0, NeighborTableList=neighbours))
        else:
            active = zdo_t.RouteStatus.Active
            routes = [zdo_t.Route(DstNWK=d.nwk, RouteStatus=active, MemoryConstrained=0, ManyToOne=0, RouteRecordRequired=0, Reserved=0, NextHop=d.parent) for d in self.devices.values() if d.joined is not None and int(d.parent) != 0x0000]
            answer = zdo(0x8032, tsn, zdo_t.Status.SUCCESS, zdo_t.Routes(Entries=len(routes), StartIndex=0, RoutingTableList=routes))

        frame = p.ReceivedAps(
            source=t.NWK(0x0000),
            destination=t.NWK(0x0000),
            has_group=t.uint1_t(0),
            aps_encrypted=t.uint1_t(0),
            reserved=t.uint6_t(0),
            group=t.uint16_t(0),
            profile_id=t.uint16_t(0),
            cluster_id=t.uint16_t(cluster | 0x8000),
            src_ep=t.uint8_t(0),
            dst_ep=t.uint8_t(0),
            lqi=t.uint8_t(255),
            rssi=t.int8s(0),
            data=t.LongOctetString(answer),
        )
        await self.notify(p.NotificationCommand.RECEIVED_APS, frame)

    async def device_zdo(self, d: Device, cluster: int, asdu: bytes) -> None:
        """A device's answer to a ZDO request: what it is, its endpoint, a binding, its neighbours, or that it does not do that."""
        tsn, args = zdo_args(cluster, asdu) if cluster in zdo_t.CLUSTERS else (asdu[0], [])
        ok = zdo_t.Status.SUCCESS
        leaving: Device | None = None
        match cluster:
            case 0x0001:
                answer = zdo(0x8001, tsn, ok, d.ieee, d.nwk)
            case 0x0002:
                answer = zdo(0x8002, tsn, ok, d.nwk, d.node_descriptor())
            case 0x0005:
                answer = zdo(0x8005, tsn, ok, d.nwk, [1])
            case 0x0004:
                simple = zdo_t.SizePrefixedSimpleDescriptor(endpoint=1, profile=0x0104, device_type=d.device_type, device_version=1, input_clusters=d.clusters, output_clusters=d.outputs)
                answer = zdo(0x8004, tsn, ok, d.nwk, simple)
            case 0x0031 if d.router:
                coordinator = zdo_t.Neighbor(
                    extended_pan_id=self.state.extended_pan_id if self.state else t.ExtendedPanId.convert("00:00:00:00:00:00:00:00"),
                    ieee=COORDINATOR,
                    nwk=t.NWK(0x0000),
                    device_type=zdo_t.Neighbor.DeviceType.Coordinator,
                    rx_on_when_idle=zdo_t.Neighbor.RxOnWhenIdle.On,
                    relationship=zdo_t.Neighbor.Relationship.Parent,
                    reserved1=0,
                    permit_joining=zdo_t.Neighbor.PermitJoins.NotAccepting,
                    reserved2=0,
                    depth=0,
                    lqi=d.lqi,
                )
                neighbours = [coordinator, *self.children(int(d.nwk))]
                answer = zdo(0x8031, tsn, ok, zdo_t.Neighbors(Entries=len(neighbours), StartIndex=0, NeighborTableList=neighbours))
            case 0x0032 if d.router:
                answer = zdo(0x8032, tsn, ok, zdo_t.Routes(Entries=0, StartIndex=0, RoutingTableList=[]))
            case 0x0034:
                # told to leave, by itself or by the router it reaches the network through: it does once it has answered
                leaving = next((o for o in self.devices.values() if o.ieee == args[0]), d)
                answer = zdo(0x8034, tsn, ok)
            case 0x0036 if d.router:
                if args[0] > 0:
                    asyncio.get_running_loop().create_task(self.join(int(d.nwk)))
                answer = zdo(0x8036, tsn, ok)
            case 0x0021 | 0x0022 | 0x0036:
                answer = zdo(cluster | 0x8000, tsn, ok)
            case _:
                if (cluster | 0x8000) not in zdo_t.CLUSTERS:
                    return
                answer = zdo(cluster | 0x8000, tsn, zdo_t.Status.NOT_SUPPORTED)

        await self.received(d, 0x0000, cluster | 0x8000, 0, 0, answer)
        if leaving is not None:
            leaving.joined = None
            log.info("%s leaves", leaving.model)

    async def device_zcl(self, d: Device, profile: int, cluster: int, src_ep: int, dst_ep: int, asdu: bytes) -> None:
        """A device's answer to a ZCL command: the attributes asked for, a setting taken, its relay switched, or that it does not do that."""
        control = asdu[0]
        at = 3 if control & MANUFACTURER_SPECIFIC else 1
        tsn, command, payload = asdu[at], asdu[at + 1], asdu[at + 2 :]
        # an answer goes back the other way: from a cluster the device serves, or to one it is a client of, such as its updates'
        back = GENERAL | NO_DEFAULT_RESPONSE | (0 if control & FROM_SERVER else FROM_SERVER)
        answer: bytes | None = None
        status = SUCCESS
        values = d.attributes.get(cluster, {})

        if control & 0x03 == GENERAL:
            match command:
                case 0x00:
                    records = b""
                    for i in range(0, len(payload) - 1, 2):
                        attribute = int.from_bytes(payload[i : i + 2], "little")
                        if attribute in values:
                            records += attribute.to_bytes(2, "little") + bytes([SUCCESS]) + value(cluster, attribute, values[attribute])
                        else:
                            records += attribute.to_bytes(2, "little") + bytes([UNSUPPORTED_ATTRIBUTE])
                    answer = zcl(back, tsn, 0x01, records)
                case 0x02 | 0x06:
                    answer = zcl(back, tsn, 0x04 if command == 0x02 else 0x07, bytes([SUCCESS]))
                case _:
                    status = UNSUPPORTED_GENERAL
        elif cluster == 0x0006 and command in (0x00, 0x01, 0x02):
            values[0x0000] = {0x00: False, 0x01: True, 0x02: not values.get(0x0000)}[command]
            asyncio.get_running_loop().create_task(self.report(d, cluster, [0x0000]))
        elif cluster != 0x0003:
            status = UNSUPPORTED_SPECIFIC

        if answer is None:
            if control & NO_DEFAULT_RESPONSE and status == SUCCESS:
                return
            answer = zcl(back, tsn, 0x0B, bytes([command, status]))

        await self.received(d, profile, cluster, dst_ep, src_ep, answer)

    async def report(self, d: Device, cluster: int, attributes: list[int]) -> None:
        """A device reporting its values, as one set up to report does."""
        values = d.attributes[cluster]
        records = b"".join(a.to_bytes(2, "little") + value(cluster, a, values[a]) for a in attributes)
        await self.received(d, 0x0104, cluster, 1, 1, zcl(GENERAL | FROM_SERVER | NO_DEFAULT_RESPONSE, d.next_tsn(), 0x0A, records))

    async def reporting(self) -> None:
        """The devices that report do, every REPORT_EVERY seconds while ZHA is connected and the network started."""
        while True:
            await asyncio.sleep(REPORT_EVERY)
            if self.ws is None or not self.started:
                continue
            for d in self.devices.values():
                if d.joined is None or d.asleep():
                    continue
                for cluster in sorted({c for c, _ in d.reports}):
                    try:
                        await self.report(d, cluster, [a for c, a in d.reports if c == cluster])
                    except Exception:
                        log.exception("reporting %s", d.model)


async def main() -> None:
    logging.basicConfig(level=logging.DEBUG if "-v" in sys.argv else logging.INFO, format="%(asctime)s %(name)s %(message)s")
    logging.getLogger("aiohttp.access").setLevel(logging.WARNING)
    radio = Radio()
    app = web.Application()
    app.router.add_get("/", radio.connected)
    runner = web.AppRunner(app)
    await runner.setup()
    await web.TCPSite(runner, "0.0.0.0", PORT).start()
    log.info("listening on %d", PORT)
    await radio.reporting()


if __name__ == "__main__":
    asyncio.run(main())
