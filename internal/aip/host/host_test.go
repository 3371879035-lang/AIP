package host_test

import (
	"reflect"
	"testing"

	"reasonix/internal/aip/execution"
	"reasonix/internal/aip/host"
)

func TestNewRequiresExplicitOwnersAndPorts(t *testing.T) {
	if _, err := host.New(host.Dependencies{}); err == nil {
		t.Fatal("TurnHost accepted missing owners and ports")
	}
}

func TestDependenciesDoNotExposeWholeRuntimeInjection(t *testing.T) {
	typ := reflect.TypeOf(host.Dependencies{})
	if _, ok := typ.FieldByName("Runtime"); ok {
		t.Fatal("TurnHost still exposes the transitional whole-Runtime owner")
	}
	field, ok := typ.FieldByName("Engine")
	if !ok || field.Type != reflect.TypeOf((*execution.Engine)(nil)) {
		t.Fatalf("Engine dependency = %v, present=%v", field.Type, ok)
	}
}
