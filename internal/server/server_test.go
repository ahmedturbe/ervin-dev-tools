package server

import (
	"strings"
	"testing"
)

func TestPageFilesHaveFixedTypes(t *testing.T) {
	// Windows' registry can map .js to text/plain, which the browser refuses for a module.
	if !strings.HasPrefix(fixed[".js"], "application/javascript") || !strings.HasPrefix(fixed[".css"], "text/css") {
		t.Error(fixed[".js"], fixed[".css"])
	}
}
