package models

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/countingticks/openvatra/core/internal/engine"
)

// kv is one key/value pair of a synthetic header; raw is the value's bytes, typ its GGUF type.
type kv struct {
	key string
	typ uint32
	raw []byte
}

func le32(v uint32) []byte { return binary.LittleEndian.AppendUint32(nil, v) }
func le64(v uint64) []byte { return binary.LittleEndian.AppendUint64(nil, v) }
func gstr(s string) []byte { return append(le64(uint64(len(s))), s...) }

func strKV(k, v string) kv        { return kv{k, typeString, gstr(v)} }
func u32KV(k string, v uint32) kv { return kv{k, typeUint32, le32(v)} }

// buildHeader builds a GGUF header with the given pairs and no tensors.
func buildHeader(version uint32, pairs ...kv) []byte {
	b := append([]byte("GGUF"), le32(version)...)
	b = append(b, le64(0)...)
	b = append(b, le64(uint64(len(pairs)))...)
	for _, p := range pairs {
		b = append(b, gstr(p.key)...)
		b = append(b, le32(p.typ)...)
		b = append(b, p.raw...)
	}
	return b
}

// vocab is a string array like the tokenizer's, to prove arrays are skipped rather than stored.
func vocab(n int) kv {
	raw := append(le32(typeString), le64(uint64(n))...)
	for i := 0; i < n; i++ {
		raw = append(raw, gstr("tok")...)
	}
	return kv{"tokenizer.ggml.tokens", typeArray, raw}
}

func TestKindRule(t *testing.T) {
	tests := []struct {
		name  string
		pairs []kv
		want  Kind
	}{
		{"chat model", []kv{strKV("general.architecture", "llama"), u32KV("llama.block_count", 32)}, KindChat},
		{"last-token pooling", []kv{strKV("general.architecture", "qwen3"), u32KV("qwen3.pooling_type", 3)}, KindEmbedding},
		{"cls pooling", []kv{strKV("general.architecture", "x"), u32KV("x.pooling_type", 2)}, KindEmbedding},
		{"mean pooling", []kv{strKV("general.architecture", "x"), u32KV("x.pooling_type", 1)}, KindEmbedding},
		{"pooling none is chat", []kv{strKV("general.architecture", "llama"), u32KV("llama.pooling_type", 0)}, KindChat},
		{"rank is a reranker", []kv{strKV("general.architecture", "bert"), u32KV("bert.pooling_type", 4)}, KindReranker},
		{"encoder architecture without pooling", []kv{strKV("general.architecture", "nomic-bert")}, KindEmbedding},
		{
			"pooling before the architecture key still counts",
			[]kv{u32KV("qwen3.pooling_type", 3), vocab(5), strKV("general.architecture", "qwen3")},
			KindEmbedding,
		},
		{"another architecture's pooling is ignored", []kv{u32KV("bert.pooling_type", 2), strKV("general.architecture", "llama")}, KindChat},
		{"signed int pooling", []kv{strKV("general.architecture", "x"), {"x.pooling_type", typeInt32, le32(2)}}, KindEmbedding},
		{"skips float, bool and u64 array values", []kv{
			{"a", typeFloat32, le32(0)}, {"b", typeBool, []byte{1}},
			{"c", typeArray, append(append(le32(typeUint64), le64(3)...), make([]byte, 24)...)},
			strKV("general.architecture", "llama"),
		}, KindChat},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, err := readHeader(bytes.NewReader(buildHeader(3, tt.pairs...)))
			if err != nil {
				t.Fatal(err)
			}
			if got := h.kind(); got != tt.want {
				t.Fatalf("kind = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestVersion2IsAccepted(t *testing.T) {
	if _, err := readHeader(bytes.NewReader(buildHeader(2, strKV("general.architecture", "llama")))); err != nil {
		t.Fatal(err)
	}
}

func TestUnreadable(t *testing.T) {
	good := buildHeader(3, strKV("general.architecture", "llama"), vocab(10))
	// The first key claims a string longer than the limit.
	hugeString := append(buildHeader(3)[:24], le64(maxStringBytes+1)...)
	hugeString[16] = 1 // one key
	tooManyKeys := append(buildHeader(3)[:16], le64(maxKeyCount+1)...)
	bigArray := buildHeader(3, kv{"a", typeArray, append(le32(typeUint8), le64(maxHeaderBytes+1)...)})
	hugeCount := buildHeader(3, kv{"a", typeArray, append(le32(typeUint64), le64(1<<62)...)})

	tests := []struct {
		name string
		data []byte
		msg  string
	}{
		{"not gguf", []byte("hello world, definitely not a model"), "not a GGUF file"},
		{"empty", nil, "not a GGUF file"},
		{"unsupported version", buildHeader(7), "unsupported GGUF version"},
		{"big endian version", append([]byte("GGUF"), 0, 0, 0, 3), "unsupported GGUF version"},
		{"truncated", good[:len(good)-5], "ends inside"},
		{"truncated early", good[:10], "ends inside"},
		{"string over limit", hugeString, "too long"},
		{"too many keys", tooManyKeys, "claims"},
		{"array past the read limit", bigArray, "larger than"},
		{"array count overflows", hugeCount, "larger than"},
		{"unknown value type", buildHeader(3, kv{"a", 99, nil}), "unknown value type"},
		{"no architecture", buildHeader(3, u32KV("x", 1)), "general.architecture"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := readHeader(bytes.NewReader(tt.data))
			if err == nil || !strings.Contains(err.Error(), tt.msg) {
				t.Fatalf("err = %v, want it to contain %q", err, tt.msg)
			}
		})
	}
}

func TestKindOfCachesByStatAndRereadsOnChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.gguf")
	write := func(data []byte, mtime time.Time) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	// "llama" and "bert" differ in length, so pad the second to the first's size: only the cache key is the same.
	chat := buildHeader(3, strKV("general.architecture", "llama"))
	embed := buildHeader(3, strKV("general.architecture", "bert"))
	embed = append(embed, make([]byte, len(chat)-len(embed))...)

	t0 := time.Now().Add(-time.Hour)
	write(chat, t0)
	if k, _ := kindOf(path); k != KindChat {
		t.Fatalf("kind = %q, want chat", k)
	}
	write(embed, t0) // same path, size and mtime: the cache answers, so the file isn't read again
	if k, _ := kindOf(path); k != KindChat {
		t.Fatalf("kind = %q, want the cached chat", k)
	}
	write(embed, t0.Add(time.Minute)) // modified: read again
	if k, _ := kindOf(path); k != KindEmbedding {
		t.Fatalf("kind = %q, want embedding after the file changed", k)
	}
}

func TestDiscoverKindsAndResolve(t *testing.T) {
	root := t.TempDir()
	put := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("chat.gguf", buildHeader(3, strKV("general.architecture", "llama")))
	put("e1.gguf", buildHeader(3, strKV("general.architecture", "bert")))
	put("e2.gguf", buildHeader(3, strKV("general.architecture", "qwen3"), u32KV("qwen3.pooling_type", 3)))
	put("rank.gguf", buildHeader(3, strKV("general.architecture", "bert"), u32KV("bert.pooling_type", 4)))
	put("junk.gguf", []byte("nope"))

	got, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]Kind{}
	for _, m := range got {
		kinds[m.ID] = m.Kind
		if m.Kind == KindUnreadable && m.Error == "" {
			t.Errorf("%s is unreadable and needs a message", m.ID)
		}
	}
	want := map[string]Kind{"chat": KindChat, "e1": KindEmbedding, "e2": KindEmbedding, "junk": KindUnreadable}
	if len(kinds) != len(want) {
		t.Fatalf("kinds = %v, want %v (the reranker is hidden)", kinds, want)
	}
	for id, k := range want {
		if kinds[id] != k {
			t.Errorf("%s: kind %q, want %q", id, kinds[id], k)
		}
	}

	for chosen, want := range map[string]string{
		"e2":   "e2", // chosen embedding model
		"":     "e1", // Automatic: the first by id
		"chat": "e1", // a chat model is ignored
		"gone": "e1",
		"junk": "e1",
	} {
		if r := ResolveEmbedding(got, chosen); r != want {
			t.Errorf("ResolveEmbedding(%q) = %q, want %q", chosen, r, want)
		}
	}
	if r := ResolveEmbedding([]Model{{ID: "chat", Kind: KindChat}}, ""); r != "" {
		t.Errorf("with only a chat model got %q, want none", r)
	}
}

// tensor is one entry of a synthetic tensor table.
type tensor struct {
	name   string
	dims   []uint64
	offset uint64
}

func arrKV(k string, vals ...uint32) kv {
	raw := append(le32(typeUint32), le64(uint64(len(vals)))...)
	for _, v := range vals {
		raw = append(raw, le32(v)...)
	}
	return kv{k, typeArray, raw}
}

// boolArrKV is an array of bools.
func boolArrKV(k string, vals ...bool) kv {
	raw := append(le32(typeBool), le64(uint64(len(vals)))...)
	for _, v := range vals {
		if v {
			raw = append(raw, 1)
		} else {
			raw = append(raw, 0)
		}
	}
	return kv{k, typeArray, raw}
}

// archKeys are the keys of a model of arch with the given layers and nothing the shape doesn't need.
func archKeys(arch string, layers uint32, extra ...kv) []kv {
	return append([]kv{
		strKV("general.architecture", arch), u32KV(arch+".context_length", 4096), u32KV(arch+".block_count", layers),
		u32KV(arch+".attention.head_count", 16), u32KV(arch+".attention.head_count_kv", 4),
		u32KV(arch+".attention.key_length", 128), u32KV(arch+".attention.value_length", 96),
	}, extra...)
}

// tableOf writes the tensor table; claimed is the count the header states.
func tableOf(tensors []tensor) []byte {
	var b []byte
	for _, x := range tensors {
		b = append(b, gstr(x.name)...)
		b = append(b, le32(uint32(len(x.dims)))...)
		for _, d := range x.dims {
			b = append(b, le64(d)...)
		}
		b = append(b, le32(0)...) // type
		b = append(b, le64(x.offset)...)
	}
	return b
}

// buildFile builds a whole GGUF file: keys, tensor table, padding to the alignment and dataBytes of zeros.
func buildFile(version uint32, pairs []kv, tensors []tensor, dataBytes int) []byte {
	b := append([]byte("GGUF"), le32(version)...)
	b = append(b, le64(uint64(len(tensors)))...)
	b = append(b, le64(uint64(len(pairs)))...)
	align := 32
	for _, p := range pairs {
		b = append(b, gstr(p.key)...)
		b = append(b, le32(p.typ)...)
		b = append(b, p.raw...)
		if p.key == "general.alignment" {
			align = int(binary.LittleEndian.Uint32(p.raw))
		}
	}
	b = append(b, tableOf(tensors)...)
	b = append(b, make([]byte, (align-len(b)%align)%align)...)
	return append(b, make([]byte, dataBytes)...)
}

func shapeOf(t *testing.T, data []byte) (header, engine.Shape) {
	t.Helper()
	h, err := readHeader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return h, h.shape(int64(len(data)))
}

func denseKeys(extra ...kv) []kv {
	return append([]kv{
		strKV("general.architecture", "llama"), u32KV("llama.context_length", 4096), u32KV("llama.block_count", 32),
		u32KV("llama.attention.head_count", 16), u32KV("llama.attention.head_count_kv", 4),
		u32KV("llama.attention.key_length", 128), u32KV("llama.attention.value_length", 96),
		u32KV("llama.embedding_length", 2048),
	}, extra...)
}

func TestShapeFromHeader(t *testing.T) {
	moeTensors := []tensor{
		{"blk.0.attn_q.weight", []uint64{4, 4}, 0},
		{"blk.0.ffn_up_exps.weight", []uint64{4, 4, 8}, 1000},
		{"blk.1.ffn_up_exps.weight", []uint64{4, 4, 8}, 3000},
	}
	tests := []struct {
		name    string
		pairs   []kv
		tensors []tensor
		data    int
		want    engine.Shape
	}{
		{
			"dense", denseKeys(), []tensor{{"blk.0.attn_q.weight", []uint64{4}, 0}}, 100,
			engine.Shape{MaxContext: 4096, Layers: 32, KVHeads: 4, KeyLen: 128, ValueLen: 96},
		},
		{
			"moe: the last expert tensor runs to the end of the file", denseKeys(u32KV("llama.expert_count", 8)), moeTensors, 5000,
			engine.Shape{MaxContext: 4096, Layers: 32, KVHeads: 4, KeyLen: 128, ValueLen: 96, ExpertBytes: 2000 + 2000},
		},
		{
			"input tables, the last running to the end of the file", denseKeys(), []tensor{
				{"token_embd.weight", []uint64{4}, 0}, {"blk.0.attn_q.weight", []uint64{4}, 100}, {"per_layer_token_embd.weight", []uint64{4}, 300},
			}, 1000,
			engine.Shape{MaxContext: 4096, Layers: 32, KVHeads: 4, KeyLen: 128, ValueLen: 96, InputBytes: 100 + 700},
		},
		{
			"expert tensors without expert_count", denseKeys(), moeTensors, 5000,
			engine.Shape{MaxContext: 4096, Layers: 32, KVHeads: 4, KeyLen: 128, ValueLen: 96},
		},
		{
			"head_count_kv as an array takes the largest", denseKeys(arrKV("llama.attention.head_count_kv", 0, 8, 4)), nil, 0,
			engine.Shape{MaxContext: 4096, Layers: 32, KVHeads: 8, KeyLen: 128, ValueLen: 96, AttentionLayers: 2},
		},
		{
			"full_attention_interval divides the layers", denseKeys(u32KV("llama.full_attention_interval", 4)), nil, 0,
			engine.Shape{MaxContext: 4096, Layers: 32, KVHeads: 4, KeyLen: 128, ValueLen: 96, AttentionLayers: 8},
		},
		{
			"the array wins over the interval", denseKeys(arrKV("llama.attention.head_count_kv", 0, 8, 4), u32KV("llama.full_attention_interval", 4)), nil, 0,
			engine.Shape{MaxContext: 4096, Layers: 32, KVHeads: 8, KeyLen: 128, ValueLen: 96, AttentionLayers: 2},
		},
		{
			"head_count_kv missing falls back to head_count",
			[]kv{strKV("general.architecture", "llama"), u32KV("llama.block_count", 2), u32KV("llama.attention.head_count", 16)}, nil, 0,
			engine.Shape{Layers: 2, KVHeads: 16},
		},
		{
			"key and value length missing fall back to embedding_length / head_count",
			[]kv{
				strKV("general.architecture", "llama"), u32KV("llama.attention.head_count", 16),
				u32KV("llama.embedding_length", 2050), u32KV("llama.attention.head_count_kv", 2),
			}, nil, 0,
			engine.Shape{KVHeads: 2, KeyLen: 128, ValueLen: 128},
		},
		{
			"keys before the architecture still count",
			[]kv{u32KV("llama.block_count", 7), vocab(3), strKV("general.architecture", "llama")}, nil, 0,
			engine.Shape{Layers: 7},
		},
		{
			"alignment 64 shifts the data start",
			denseKeys(u32KV("llama.expert_count", 2), u32KV("general.alignment", 64)),
			[]tensor{{"blk.0.ffn_gate_exps.weight", []uint64{1}, 0}}, 300,
			engine.Shape{MaxContext: 4096, Layers: 32, KVHeads: 4, KeyLen: 128, ValueLen: 96, ExpertBytes: 300},
		},
		{
			"a tensor with 9 dimensions fails the table", denseKeys(u32KV("llama.expert_count", 2)),
			[]tensor{{"blk.0.ffn_gate_exps.weight", make([]uint64, 9), 0}}, 300,
			engine.Shape{MaxContext: 4096, KVHeads: 4, KeyLen: 128, ValueLen: 96},
		},
		{
			"an offset past the end of the file fails the table", denseKeys(u32KV("llama.expert_count", 2)),
			[]tensor{{"blk.0.ffn_gate_exps.weight", []uint64{1}, 1000}}, 300,
			engine.Shape{MaxContext: 4096, KVHeads: 4, KeyLen: 128, ValueLen: 96},
		},
	}
	// Sliding windows (decision 52): every case has 4096 tokens of context, 4 KV heads and 128/96 key/value lengths.
	sliding := func(layers, window, slidingLayers int) engine.Shape {
		return engine.Shape{MaxContext: 4096, Layers: layers, KVHeads: 4, KeyLen: 128, ValueLen: 96,
			SlidingWindow: window, SlidingLayers: slidingLayers}
	}
	tests = append(tests, []struct {
		name    string
		pairs   []kv
		tensors []tensor
		data    int
		want    engine.Shape
	}{
		{"gemma3 slides 5 of every 6 layers", archKeys("gemma3", 12, u32KV("gemma3.attention.sliding_window", 1024)), nil, 0, sliding(12, 1024, 10)},
		{"gemma3 without a window has none", archKeys("gemma3", 12), nil, 0, sliding(12, 0, 0)},
		{"gemma2 has a default window", archKeys("gemma2", 8), nil, 0, sliding(8, 4096, 4)},
		{"a bool array counts its true entries", archKeys("gemma4", 6, u32KV("gemma4.attention.sliding_window", 512),
			boolArrKV("gemma4.attention.sliding_window_pattern", true, true, true, true, true, false)), nil, 0, sliding(6, 512, 5)},
		{"an int pattern", archKeys("cohere2", 8, u32KV("cohere2.attention.sliding_window", 4096),
			u32KV("cohere2.attention.sliding_window_pattern", 4)), nil, 0, sliding(8, 4096, 6)},
		{"llama4 always has 8192", archKeys("llama4", 8, u32KV("llama4.attention.sliding_window", 4096)), nil, 0, sliding(8, 8192, 6)},
		{"exaone4 with 32 layers has none", archKeys("exaone4", 32, u32KV("exaone4.attention.sliding_window", 4096)), nil, 0, sliding(32, 0, 0)},
		{"exaone4 with 64 layers slides 3 in 4", archKeys("exaone4", 64, u32KV("exaone4.attention.sliding_window", 4096)), nil, 0, sliding(64, 4096, 48)},
		{"an architecture without a pattern has none", archKeys("llama", 8, u32KV("llama.attention.sliding_window", 4096)), nil, 0, sliding(8, 0, 0)},
	}...)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := buildFile(3, tt.pairs, tt.tensors, tt.data)
			h, got := shapeOf(t, data)
			if got != tt.want {
				t.Fatalf("shape = %+v, want %+v", got, tt.want)
			}
			if h.kind() != KindChat {
				t.Fatalf("kind = %q, want chat", h.kind())
			}
		})
	}
}

func TestTensorCountOverLimitFailsTheTableOnly(t *testing.T) {
	data := buildFile(3, denseKeys(u32KV("llama.expert_count", 2)), nil, 0)
	copy(data[8:16], le64(maxTensorCount+1)) // claim a million and one tensors; none follow
	h, got := shapeOf(t, data)
	if got.Layers != 0 || got.ExpertBytes != 0 || got.KVHeads != 4 || h.kind() != KindChat {
		t.Fatalf("shape = %+v kind %q, want the keys kept, Layers and ExpertBytes 0, chat", got, h.kind())
	}
	if cap(h.tensors) != 0 {
		t.Fatalf("allocated room for %d tensors", cap(h.tensors))
	}
}

func TestKindOfCachesTheShape(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.gguf")
	a := buildFile(3, denseKeys(), nil, 8)
	b := buildFile(3, append(denseKeys()[:2:2], denseKeys()[3:]...), nil, 8) // another shape, other length
	b = append(b, make([]byte, len(a)-len(b))...)
	if len(b) != len(a) {
		t.Fatalf("test setup: %d != %d", len(a), len(b))
	}
	t0 := time.Now().Add(-time.Hour)
	write := func(data []byte, mtime time.Time) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	write(a, t0)
	if l := inspect(path, true).shape.Layers; l != 32 {
		t.Fatalf("Layers = %d, want 32", l)
	}
	write(b, t0)
	if l := inspect(path, true).shape.Layers; l != 32 {
		t.Fatalf("Layers = %d, want the cached 32", l)
	}
	write(b, t0.Add(time.Minute))
	if l := inspect(path, true).shape.Layers; l != 0 {
		t.Fatalf("Layers = %d, want 0 after the file changed", l)
	}
}

func TestDiscoverReadsGeneralName(t *testing.T) {
	root := t.TempDir()
	put := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("named.gguf", buildHeader(3, strKV("general.architecture", "llama"), strKV("general.name", "  Gemma 3 12B ")))
	put("odd.gguf", buildHeader(3, strKV("general.architecture", "llama"), u32KV("general.name", 7)))

	got, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, m := range got {
		names[m.ID] = m.GeneralName
		if m.Kind != KindChat {
			t.Errorf("%s: kind %q, want chat", m.ID, m.Kind)
		}
	}
	if names["named"] != "Gemma 3 12B" || names["odd"] != "" {
		t.Fatalf("general names = %v", names)
	}
}

// blockTensors is a tensor table with token_embd.weight, one blk.N.attn_norm.weight per block and output.weight,
// 32 bytes apart from offset 0; the file needs 32 × len(result) data bytes.
func blockTensors(blocks ...int) []tensor {
	ts := []tensor{{"token_embd.weight", []uint64{1}, 0}}
	for _, b := range blocks {
		ts = append(ts, tensor{fmt.Sprintf("blk.%d.attn_norm.weight", b), []uint64{1}, uint64(32 * len(ts))})
	}
	return append(ts, tensor{"output.weight", []uint64{1}, uint64(32 * len(ts))})
}

// blockRange is from … to, both included, without the skipped blocks.
func blockRange(from, to int, skip ...int) []int {
	var out []int
	for b := from; b <= to; b++ {
		if !slices.Contains(skip, b) {
			out = append(out, b)
		}
	}
	return out
}

// layerKeys are a llama model's keys with block_count and, when nextn >= 0, nextn_predict_layers.
func layerKeys(blockCount, nextn int, extra ...kv) []kv {
	keys := []kv{strKV("general.architecture", "llama"), u32KV("llama.block_count", uint32(blockCount))}
	if nextn >= 0 {
		keys = append(keys, u32KV("llama.nextn_predict_layers", uint32(nextn)))
	}
	return append(keys, extra...)
}

// withBlocks is a whole file holding blockTensors(blocks...).
func withBlocks(keys []kv, blocks ...int) []byte {
	ts := blockTensors(blocks...)
	return buildFile(3, keys, ts, 32*len(ts))
}

// discoverOne writes data as the only model under a new folder and returns what Discover lists.
func discoverOne(t *testing.T, data []byte) Model {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "m.gguf"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Discover(root)
	if err != nil || len(got) != 1 {
		t.Fatalf("Discover = %+v, %v; want one model", got, err)
	}
	return got[0]
}

func TestDiscoverIncompleteModels(t *testing.T) {
	draft := withBlocks(layerKeys(49, 1), 48)
	pastTheEnd := blockTensors(blockRange(0, 48)...)
	for i := range pastTheEnd {
		pastTheEnd[i].offset += 1 << 30
	}
	tests := []struct {
		name    string
		data    []byte
		kind    Kind
		message string // the Error of an unreadable model
		mtp     int    // Shape.MTPLayers
	}{
		{"only the MTP layer", draft, KindUnreadable, "Not a complete model: it holds 1 of 49 layers. It may be a draft " +
			"file for faster replies; download the model's main file instead.", 0},
		{"all 49 blocks with nextn 1", withBlocks(layerKeys(49, 1), blockRange(0, 48)...), KindChat, "", 1},
		{"MTP layer stripped", withBlocks(layerKeys(49, 1), blockRange(0, 47)...), KindChat, "", 0},
		{"no nextn key", withBlocks(layerKeys(49, -1), blockRange(0, 48)...), KindChat, "", 0},
		{"a block missing in the middle", withBlocks(layerKeys(49, -1), blockRange(0, 48, 20)...), KindUnreadable, IncompleteMessage(48, 49), 0},
		{"no blk. tensors is not judged", withBlocks(layerKeys(49, -1)), KindChat, "", 0},
		{"an embedding model with a gap is not judged", withBlocks(layerKeys(49, -1, u32KV("llama.pooling_type", 1)), 0, 5), KindEmbedding, "", 0},
		{"enc.blk. tensors are not judged", buildFile(3, layerKeys(49, -1), []tensor{{"enc.blk.0.attn_q.weight", []uint64{1}, 0}}, 32), KindChat, "", 0},
		{"a table that fails to parse is not judged", buildFile(3, layerKeys(49, -1), []tensor{{"blk.0.attn_q.weight", make([]uint64, 9), 0}}, 32), KindChat, "", 0},
		{"offsets past the file size with every block present", buildFile(3, layerKeys(49, -1), pastTheEnd, 0), KindChat, "", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := discoverOne(t, tt.data)
			if m.Kind != tt.kind || m.Error != tt.message {
				t.Fatalf("kind %q, error %q; want %q, %q", m.Kind, m.Error, tt.kind, tt.message)
			}
			if m.Shape.MTPLayers != tt.mtp {
				t.Fatalf("MTPLayers = %d, want %d", m.Shape.MTPLayers, tt.mtp)
			}
			if tt.kind == KindUnreadable && m.Shape != (engine.Shape{FileBytes: m.SizeBytes}) {
				t.Fatalf("shape = %+v, want only FileBytes %d", m.Shape, m.SizeBytes)
			}
		})
	}

	t.Run("nextn does not change the shape", func(t *testing.T) {
		with := discoverOne(t, withBlocks(layerKeys(49, 1), blockRange(0, 48)...)).Shape
		without := discoverOne(t, withBlocks(layerKeys(49, -1), blockRange(0, 48)...)).Shape
		if with.MTPLayers != 1 {
			t.Fatalf("MTPLayers with nextn = %d, want 1", with.MTPLayers)
		}
		with.FileBytes, without.FileBytes = 0, 0
		with.MTPLayers, without.MTPLayers = 0, 0
		if with != without || with.Layers != 49 {
			t.Fatalf("shape with nextn %+v, without %+v", with, without)
		}
	})
	t.Run("a table that fails to parse keeps the shape unknown", func(t *testing.T) {
		m := discoverOne(t, buildFile(3, layerKeys(49, -1), []tensor{{"blk.0.attn_q.weight", make([]uint64, 9), 0}}, 32))
		if m.Shape.Layers != 0 {
			t.Fatalf("Layers = %d, want 0 (unknown)", m.Shape.Layers)
		}
	})
}

func TestMTPLayers(t *testing.T) {
	tests := []struct {
		name              string
		blockCount, nextn int
		blocks            []int
		want              int
	}{
		{"nextn 0", 50, 0, blockRange(0, 49), 0},
		{"every MTP block present", 50, 2, blockRange(0, 49), 2},
		{"last MTP block missing", 50, 2, blockRange(0, 48), 0},
		{"nextn equals block count", 2, 2, blockRange(0, 1), 0},
		{"nextn above block count", 2, 3, blockRange(0, 1), 0},
		{"no blocks", 50, 2, nil, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := mtpLayers(tt.blockCount, tt.nextn, tt.blocks); got != tt.want {
				t.Fatalf("mtpLayers(%d, %d, …) = %d, want %d", tt.blockCount, tt.nextn, got, tt.want)
			}
		})
	}
}

func TestCheckHeader(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		want string
	}{
		{"draft file", withBlocks(layerKeys(49, 1), 48), IncompleteMessage(1, 49)},
		{"full file", withBlocks(layerKeys(49, 1), blockRange(0, 48)...), ""},
		{"no blk. tensors", withBlocks(layerKeys(49, -1)), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := CheckHeader(bytes.NewReader(tt.data))
			if err != nil || got != tt.want {
				t.Fatalf("CheckHeader = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
	if _, err := CheckHeader(bytes.NewReader([]byte("not a model at all"))); err == nil {
		t.Fatal("a non-GGUF stream gave no error")
	}
}

func TestThinkingFromChatTemplate(t *testing.T) {
	none := []string{}
	tests := []struct {
		name string
		tpl  *string
		want Thinking
	}{
		{"qwen3 toggles", ptr("{%- if enable_thinking is defined and enable_thinking is false %}<think>\n\n</think>{%- endif %}"), Thinking{ThinkingToggle, none}},
		{"deepseek r1 always thinks", ptr("{{ bos }}<｜Assistant｜><think>\n"), Thinking{ThinkingAlways, none}},
		{"gpt-oss passes its effort through", ptr(`{%- if not reasoning_effort is defined %}{%- set reasoning_effort = "medium" %}{%- endif %}Reasoning: {{ reasoning_effort }}`), Thinking{ThinkingAlways, []string{"low", "medium", "high"}}},
		{"bonsai lists the efforts it takes", ptr(`{%- set e = reasoning_effort|default('xhigh') %}{%- if e not in ('xhigh', 'medium', 'low') %}{{- raise_exception('Unexpected reasoning effort') }}{%- endif %}`), Thinking{ThinkingAlways, []string{"low", "medium", "xhigh"}}},
		{"toggle with listed efforts", ptr(`{%- if enable_thinking %}{%- if reasoning_effort in ["high", "max"] %}{%- endif %}{%- endif %}`), Thinking{ThinkingToggle, []string{"high", "max"}}},
		{"plain template", ptr("{% for message in messages %}{{ message.content }}{% endfor %}"), Thinking{ThinkingNone, none}},
		{"no template key", nil, Thinking{ThinkingNone, none}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			keys := denseKeys()
			if tc.tpl != nil {
				keys = append(keys, strKV("tokenizer.chat_template", *tc.tpl))
			}
			if got := discoverOne(t, buildHeader(3, keys...)).Thinking; !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Thinking = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func ptr(s string) *string { return &s }
