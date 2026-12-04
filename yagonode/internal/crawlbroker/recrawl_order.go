package crawlbroker

import "encoding/json"

func persistedRecrawl(data []byte) bool {
	var order struct {
		Recrawl bool
	}

	return json.Unmarshal(data, &order) == nil && order.Recrawl
}
