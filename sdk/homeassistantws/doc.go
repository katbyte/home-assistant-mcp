// Package homeassistantws is the connection a Home Assistant is talked to through: one websocket, logged in once, that any number of calls and
// subscriptions share. It is written by hand, where the calls themselves are generated in sdk/homeassistant, because how a Home Assistant is
// reached is not in its source's list of commands.
//
//	conn, err := homeassistantws.New("https://homeassistant.local:8123", token)
//	ha, err := homeassistantclient.New(conn)
//	devices, err := ha.ConfigDeviceRegistry.List(ctx)
//
//	sub, err := conn.Subscribe(ctx, "subscribe_events", map[string]any{"event_type": "state_changed"}, func(event json.RawMessage) { ... })
//	defer sub.Close(ctx)
//
// Nothing is dialled until the first call, or Connect. A connection that went away is dialled again by the next call; its subscriptions ended
// with it. ReadsOnly makes one that refuses every change, and KeepAlive one that notices a Home Assistant gone quiet.
package homeassistantws
