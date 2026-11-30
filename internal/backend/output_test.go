package backend

import (
	"strings"
	"testing"
)

func TestTaskOutputAcrossSSHPackets(t *testing.T) {
	job := &task{capacity: 100, changed: make(chan struct{})}
	stream := capture{limit: 100, onWrite: job.write}
	value := "前端😀\r\n"
	for _, octet := range []byte(value) {
		stream.Write([]byte{octet})
	}
	stream.flush()
	first, _ := job.output(0, 2)
	rest, _ := job.output(first["next"].(int), 100)
	if first["text"].(string)+rest["text"].(string) != value || rest["next"] != 6 {
		t.Fatalf("UTF-16 task cursor: %v, %v", first, rest)
	}
}
func TestHeadTailOutput(t *testing.T) {
	stream := capture{limit: 6}
	stream.Write([]byte("ab"))
	stream.Write([]byte("cdefghij"))
	got := stream.String()
	if !strings.HasPrefix(got, "ab") || !strings.HasSuffix(got, "ghij") || !strings.Contains(got, "省略 4 字节") {
		t.Fatal(got)
	}
}
