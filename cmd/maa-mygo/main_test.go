package main

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/keleus/maa-mygo/internal/client"
)

func TestArgumentsAndBundle(t *testing.T) {
	for _, op := range []string{"--build-coreml", "--install-coreml", "--use-official-core"} {
		if got, arg, err := arguments([]string{op}); got != op || arg != "" || err != nil {
			t.Fatal(op, err)
		}
		if _, _, err := arguments([]string{op, "alpha"}); err == nil {
			t.Fatal("unexpected channel override", op)
		}
	}
	for _, args := range [][]string{{"--worker", "other"}, {"--install", "foo"}, {"--verify-task"}, {"--init", "x"}, {"--unknown"}, {"--config", " "}, {"--control", "a", "b"}} {
		if _, _, err := arguments(args); err == nil {
			t.Fatal(args)
		}
	}
	for _, args := range [][]string{nil, {"--verify"}, {"--install", "alpha"}, {"--setup", "stable"}, {"--check", "beta"}, {"--runtime"}, {"--verify-task", "uuid"}} {
		if _, _, err := arguments(args); err != nil {
			t.Fatal(args, err)
		}
	}
	data, err := os.ReadFile("../../mygo.json")
	if err != nil {
		t.Fatal(err)
	}
	var app struct{ Name, Identifier, Version, Slug string }
	if json.Unmarshal(data, &app) != nil || app.Name != client.AppName || app.Identifier != client.Bundle || app.Version != client.Version || "keleus/"+app.Slug != client.Repo {
		t.Fatal(app)
	}
}
