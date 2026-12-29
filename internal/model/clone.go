package model

import "reflect"

// Clone returns a report that shares nothing with this one.
//
// Written with reflection on purpose. A hand written clone of a struct with
// three dozen slices goes stale the first time somebody adds a field, and it
// goes stale silently: the copy keeps working, it just shares one list with
// the original, and the mistake shows up much later as a report that changed
// under somebody. Reflection cannot forget a field.
//
// What it is for: Task.Report hands a report to a caller while the scan that
// built it is still running. Assigning the struct copies pointers and slice
// headers, so sorting the copy's repositories, or clearing an address on its
// profile, would write into the live report.
func (r Report) Clone() Report {
	return deepCopy(reflect.ValueOf(r)).Interface().(Report)
}

// deepCopy copies v, following pointers, slices, maps and interfaces. Arrays
// and structs are walked field by field. Everything else is a value and is
// returned as it is: that covers the numbers, strings, bools and time.Time
// this package is made of.
//
// Cycles are not handled, and a report has none: it is a tree of records
// built from API answers, with no record pointing back at a parent.
func deepCopy(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Ptr:
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type().Elem())
		out.Elem().Set(deepCopy(v.Elem()))
		return out
	case reflect.Slice:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := 0; i < v.Len(); i++ {
			out.Index(i).Set(deepCopy(v.Index(i)))
		}
		return out
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		iter := v.MapRange()
		for iter.Next() {
			out.SetMapIndex(deepCopy(iter.Key()), deepCopy(iter.Value()))
		}
		return out
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type()).Elem()
		out.Set(deepCopy(v.Elem()))
		return out
	case reflect.Array:
		out := reflect.New(v.Type()).Elem()
		for i := 0; i < v.Len(); i++ {
			out.Index(i).Set(deepCopy(v.Index(i)))
		}
		return out
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		for i := 0; i < v.NumField(); i++ {
			// An unexported field cannot be set through reflection. The
			// report and everything in it is exported, by necessity: it is
			// marshalled to JSON. time.Time is the one struct here with
			// unexported fields, and it is a value with no pointers out,
			// so copying it whole is right.
			if !out.Type().Field(i).IsExported() {
				return v
			}
			out.Field(i).Set(deepCopy(v.Field(i)))
		}
		return out
	default:
		return v
	}
}
