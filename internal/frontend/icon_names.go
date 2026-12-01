package frontend

import "regexp"

func spriteIconNames(sprite []byte) map[string]bool {
	result := map[string]bool{}
	for _, match := range regexp.MustCompile(`<symbol id="([^"]+)"`).FindAllSubmatch(sprite, -1) {
		result[string(match[1])] = true
	}
	return result
}
