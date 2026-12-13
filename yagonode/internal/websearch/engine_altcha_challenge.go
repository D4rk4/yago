package websearch

import (
	"path"
	"strings"
)

func altchaLoader(tag, key, value string) bool {
	location, _, _ := strings.Cut(value, "?")
	return tag == "script" && key == "src" && path.Base(location) == "altcha.js"
}
