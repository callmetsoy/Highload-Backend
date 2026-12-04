package benchmark

import (
	"encoding/json"
	"testing"

	"google.golang.org/protobuf/proto"

	"sis2/gen"
)

func BenchmarkPayloadSize(b *testing.B) {
	restReq := map[string]string{
		"long_url":        "https://example.com/very/long/path?param=1",
		"idempotency_key": "6f1c1234-5678-90ab-cdef-1234567890ab",
	}
	protoReq := &gen.CreateUrlRequest{
		LongUrl:        "https://example.com/very/long/path?param=1",
		IdempotencyKey: "6f1c1234-5678-90ab-cdef-1234567890ab",
	}
	jsonPayload, err := json.Marshal(restReq)
	if err != nil {
		b.Fatal(err)
	}
	protoPayload, err := proto.Marshal(protoReq)
	if err != nil {
		b.Fatal(err)
	}

	b.Run("JSON", func(b *testing.B) {
		b.ReportAllocs()
		b.ReportMetric(float64(len(jsonPayload)), "payload_bytes/op")
		for i := 0; i < b.N; i++ {
			if _, err := json.Marshal(restReq); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("Protobuf", func(b *testing.B) {
		b.ReportAllocs()
		b.ReportMetric(float64(len(protoPayload)), "payload_bytes/op")
		for i := 0; i < b.N; i++ {
			if _, err := proto.Marshal(protoReq); err != nil {
				b.Fatal(err)
			}
		}
	})
}
