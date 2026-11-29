package main

import (
	"reflect"
	"testing"
)

// TestAppBindingSurface pins the Wails binding surface to the PLAN 2 table.
//
// Wails can bind at most one non-error return value, so UpdateSeries returns the
// UpdateSeriesResult struct that carries both the series view and the PLAN 2
// `warnings []string`; every other row matches the table literally.
func TestAppBindingSurface(t *testing.T) {
	occurrences := reflect.TypeOf([]OccurrenceView{})
	calendars := reflect.TypeOf([]CalendarView{})
	errType := reflect.TypeOf((*error)(nil)).Elem()

	want := map[string]struct {
		params  []reflect.Type
		returns []reflect.Type
	}{
		"GetOccurrences": {
			params:  []reflect.Type{reflect.TypeOf(int64(0)), reflect.TypeOf(int64(0))},
			returns: []reflect.Type{occurrences, errType},
		},
		"CreateSeries": {
			params:  []reflect.Type{reflect.TypeOf(SeriesRequest{})},
			returns: []reflect.Type{reflect.TypeOf(SeriesView{}), errType},
		},
		"UpdateSeries": {
			params:  []reflect.Type{reflect.TypeOf(""), reflect.TypeOf(SeriesRequest{})},
			returns: []reflect.Type{reflect.TypeOf(UpdateSeriesResult{}), errType},
		},
		"DeleteSeries": {
			params:  []reflect.Type{reflect.TypeOf("")},
			returns: []reflect.Type{errType},
		},
		"OverrideOccurrence": {
			params:  []reflect.Type{reflect.TypeOf(""), reflect.TypeOf(OverrideRequest{})},
			returns: []reflect.Type{reflect.TypeOf(OccurrenceView{}), errType},
		},
		"SkipOccurrence": {
			params:  []reflect.Type{reflect.TypeOf("")},
			returns: []reflect.Type{errType},
		},
		"RestoreOccurrence": {
			params:  []reflect.Type{reflect.TypeOf("")},
			returns: []reflect.Type{reflect.TypeOf(OccurrenceView{}), errType},
		},
		"TriggerSync": {
			params:  nil,
			returns: []reflect.Type{errType},
		},
		"GetSyncStatus": {
			params:  nil,
			returns: []reflect.Type{reflect.TypeOf(SyncStatus{}), errType},
		},
		"GetCalendars": {
			params:  nil,
			returns: []reflect.Type{calendars, errType},
		},
		"LoadCalendars": {
			params:  []reflect.Type{reflect.TypeOf("")},
			returns: []reflect.Type{calendars, errType},
		},
		"SaveSettings": {
			params:  []reflect.Type{reflect.TypeOf(Settings{})},
			returns: []reflect.Type{errType},
		},
		"GetSettings": {
			params:  nil,
			returns: []reflect.Type{reflect.TypeOf(Settings{}), errType},
		},
		"TestConnection": {
			params:  []reflect.Type{reflect.TypeOf("")},
			returns: []reflect.Type{reflect.TypeOf(ConnectionResult{}), errType},
		},
		// Added in this batch: PLAN 8.1 "拖回默认位置恢复 active".
		"ResetOccurrence": {
			params:  []reflect.Type{reflect.TypeOf("")},
			returns: []reflect.Type{reflect.TypeOf(OccurrenceView{}), errType},
		},
		// Added in this batch: "编辑整个系列" needs the stored definition.
		"GetSeries": {
			params:  []reflect.Type{reflect.TypeOf("")},
			returns: []reflect.Type{reflect.TypeOf(SeriesView{}), errType},
		},
		// Batch 1 (Phase 2 backend): the "已跳过" list and the SP rule import.
		"GetSkippedOccurrences": {
			params:  []reflect.Type{reflect.TypeOf(int64(0)), reflect.TypeOf(int64(0))},
			returns: []reflect.Type{occurrences, errType},
		},
		"ImportSPRules": {
			params:  nil,
			returns: []reflect.Type{reflect.TypeOf(ImportResult{}), errType},
		},
	}

	app := reflect.TypeOf(&App{})
	for name, shape := range want {
		method, ok := app.MethodByName(name)
		if !ok {
			t.Errorf("App is missing the binding %s", name)
			continue
		}
		mt := method.Type // receiver, params..., returns...

		gotParams := make([]reflect.Type, 0, mt.NumIn()-1)
		for i := 1; i < mt.NumIn(); i++ {
			gotParams = append(gotParams, mt.In(i))
		}
		if !sameTypes(gotParams, shape.params) {
			t.Errorf("%s params = %v; want %v", name, gotParams, shape.params)
		}

		gotReturns := make([]reflect.Type, 0, mt.NumOut())
		for i := 0; i < mt.NumOut(); i++ {
			gotReturns = append(gotReturns, mt.Out(i))
		}
		if !sameTypes(gotReturns, shape.returns) {
			t.Errorf("%s returns = %v; want %v", name, gotReturns, shape.returns)
		}

		// Wails cannot marshal channels/funcs/complex numbers or map an
		// interface{} argument; check the argument and result types stay
		// JSON-shaped so `wails build` can generate bindings.
		for i := 0; i < mt.NumIn(); i++ {
			if !wailsBindable(mt.In(i)) {
				t.Errorf("%s argument %d has type %v, which Wails cannot bind", name, i, mt.In(i))
			}
		}
		nonError := 0
		for i := 0; i < mt.NumOut(); i++ {
			out := mt.Out(i)
			if out == errType {
				continue
			}
			nonError++
			if !wailsBindable(out) {
				t.Errorf("%s result %d has type %v, which Wails cannot bind", name, i, out)
			}
		}
		if nonError > 1 || mt.NumOut() > 2 {
			t.Errorf("%s returns %d values (%d non-error); Wails binds at most one value plus error",
				name, mt.NumOut(), nonError)
		}
	}

	// The PLAN 2 row for UpdateSeries must stay complete: series view + warnings.
	result := reflect.TypeOf(UpdateSeriesResult{})
	for name, wantType := range map[string]reflect.Type{
		"Series":   reflect.TypeOf(SeriesView{}),
		"Warnings": reflect.TypeOf([]string{}),
	} {
		f, ok := result.FieldByName(name)
		if !ok {
			t.Errorf("UpdateSeriesResult is missing %s", name)
			continue
		}
		if f.Type != wantType {
			t.Errorf("UpdateSeriesResult.%s = %v; want %v", name, f.Type, wantType)
		}
	}
}

// TestOccurrenceViewCarriesSeriesDefault pins the fields the drag-back detection
// relies on (PLAN 4.3 / 8.1).
func TestOccurrenceViewCarriesSeriesDefault(t *testing.T) {
	view := reflect.TypeOf(OccurrenceView{})
	for _, field := range []string{"DefaultStartMS", "DefaultEndMS", "StartMS", "EndMS", "SlotDate", "Status", "ReadOnly"} {
		if _, ok := view.FieldByName(field); !ok {
			t.Errorf("OccurrenceView is missing %s", field)
		}
	}
	startField, ok := view.FieldByName("DefaultStartMS")
	if !ok || startField.Tag.Get("json") != "defaultStartMs" {
		t.Errorf("DefaultStartMS json tag = %q; want defaultStartMs", startField.Tag.Get("json"))
	}
	endField, ok := view.FieldByName("DefaultEndMS")
	if !ok || endField.Tag.Get("json") != "defaultEndMs" {
		t.Errorf("DefaultEndMS json tag = %q; want defaultEndMs", endField.Tag.Get("json"))
	}
}

// TestSettingsHasNoPasswordOutput pins the write-only credential contract at the
// struct level: password inputs exist, but they serialise to nothing when empty.
func TestSettingsHasNoPasswordOutput(t *testing.T) {
	settings := reflect.TypeOf(Settings{})
	for _, field := range []string{"WeComPassword", "ICloudPassword"} {
		f, ok := settings.FieldByName(field)
		if !ok {
			t.Errorf("Settings is missing %s", field)
			continue
		}
		if tag := f.Tag.Get("json"); tag != "wecomPassword,omitempty" && tag != "icloudPassword,omitempty" {
			t.Errorf("Settings.%s json tag = %q; want omitempty", field, tag)
		}
	}
	for _, field := range []string{"WeComPasswordStored", "ICloudPasswordStored", "ReadCalendarIDs"} {
		if _, ok := settings.FieldByName(field); !ok {
			t.Errorf("Settings is missing %s", field)
		}
	}
}

// sameTypes compares two type lists, treating nil and empty as equal.
func sameTypes(got, want []reflect.Type) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// wailsBindable reports whether a type can cross the JS/Go boundary.
func wailsBindable(t reflect.Type) bool {
	if t == nil {
		return false
	}
	if t == reflect.TypeOf((*error)(nil)).Elem() {
		return true
	}
	switch t.Kind() {
	case reflect.Bool,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64,
		reflect.String:
		return true
	case reflect.Slice, reflect.Array:
		return wailsBindable(t.Elem())
	case reflect.Map:
		return wailsBindable(t.Key()) && wailsBindable(t.Elem())
	case reflect.Ptr:
		return wailsBindable(t.Elem())
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			if !t.Field(i).IsExported() {
				continue
			}
			if !wailsBindable(t.Field(i).Type) {
				return false
			}
		}
		return true
	}
	return false
}
