package main

import "testing"

func TestChooseLocalChatModelSkipsEmbeddings(t *testing.T) {
	got := chooseLocalChatModel([]string{"all-minilm:latest", "qwen2.5vl:3b", "qwen2.5:3b", "qwen3:4b"})
	if got != "qwen2.5:3b" {
		t.Fatalf("chose %q", got)
	}
	if chooseLocalChatModel([]string{"nomic-embed-text", "bge-m3"}) != "" {
		t.Fatal("embedding models were treated as chat models")
	}
	if chooseLocalChatModel([]string{"qwen2.5vl:3b"}) != "qwen2.5vl:3b" {
		t.Fatal("a vision chat model should be used when it is the only chat model")
	}
}
