package node

import (
	"encoding/json"
	"os"
)

func osHostname() (string, error) { return os.Hostname() }

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }
