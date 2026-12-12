package main

// libraries are the texts Home Assistant's commands take from libraries outside its own source, which the scan cannot follow: each is a
// field's name, given by the library a release pins. They are read from the library's source at that pin, named beside each.
var libraries = map[string]map[string]string{
	// zha 2.5.2, zha/application/const.py
	"zha.application.const": {
		"ATTR_ATTRIBUTE":    "attribute",
		"ATTR_CLUSTER_ID":   "cluster_id",
		"ATTR_CLUSTER_TYPE": "cluster_type",
		"ATTR_ENDPOINT_ID":  "endpoint_id",
		"ATTR_IEEE":         "ieee",
		"ATTR_MANUFACTURER": "manufacturer",
		"ATTR_MEMBERS":      "members",
		"ATTR_TYPE":         "type",
	},
}
