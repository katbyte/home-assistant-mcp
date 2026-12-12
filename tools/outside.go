package tools

// answerLength is the longest any one piece of text in an answer is let be: a name or a log line is short, and one that is not is cut.
const answerLength = 16 << 10

// handles are the answer fields a later call hands back, which must go back as they came: ids and the names things are asked for by.
var handles = []string{"id", "entity_id", "device_id", "area_id", "entry_id", "issue_id", "name", "domain", "integration", "area", "device", "attributes", "via_device_id", "labels"}

// serverSaid are the answer fields that carry Home Assistant's own words for what went wrong, where an address may be quoted with a key on it.
var serverSaid = []string{"message", "exception", "detail", "reason", "note"}
