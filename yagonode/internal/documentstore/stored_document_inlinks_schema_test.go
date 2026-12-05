package documentstore

import (
	"encoding"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestStoredDocumentInlinksMirrorsDocumentSchema(t *testing.T) {
	comparison := documentJSONComparison{visited: make(map[string]bool)}
	if err := comparison.compareFields(
		reflect.TypeFor[Document](),
		reflect.TypeFor[storedDocumentInlinks](),
		"Document",
	); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"Document.ContentQuality.Score",
		"Document.ContentSafety.Rating",
		"Document.Inlinks[].URL",
		"Document.OutboundAnchors[].Text",
		"Document.Images[].URL",
		"Document.Metadata key",
		"Document.Metadata value",
	} {
		if !comparison.visited[path] {
			t.Fatalf("schema path %s was not visited", path)
		}
	}
}

func TestDocumentJSONComparisonChecksNestedFields(t *testing.T) {
	type reference struct {
		Nested struct {
			Value string `json:"value"`
		}
	}
	type extra struct {
		Nested struct {
			Value string `json:"value"`
			Other string
		}
	}
	type renamed struct {
		Nested struct {
			Value string `json:"renamed"`
		}
	}
	type changed struct {
		Nested struct {
			Value bool `json:"value"`
		}
	}
	for _, tc := range []struct {
		name       string
		document   reflect.Type
		projection reflect.Type
		wantError  bool
	}{
		{name: "matching", document: reflect.TypeFor[reference](), projection: reflect.TypeFor[reference]()},
		{name: "unmirrored_document_field", document: reflect.TypeFor[extra](), projection: reflect.TypeFor[reference](), wantError: true},
		{name: "extra_projection_field", document: reflect.TypeFor[reference](), projection: reflect.TypeFor[extra](), wantError: true},
		{name: "changed_json_name", document: reflect.TypeFor[reference](), projection: reflect.TypeFor[renamed](), wantError: true},
		{name: "changed_kind", document: reflect.TypeFor[reference](), projection: reflect.TypeFor[changed](), wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			comparison := documentJSONComparison{visited: make(map[string]bool)}
			err := comparison.compareFields(tc.document, tc.projection, "Document")
			if (err != nil) != tc.wantError {
				t.Fatalf("comparison error=%v, want error=%t", err, tc.wantError)
			}
		})
	}
}

func TestDocumentJSONComparisonRequiresExactTypes(t *testing.T) {
	type namedString string
	type otherString string
	type namedRecord struct{ Value string }
	type otherRecord struct{ Value string }

	for _, tc := range []struct {
		name       string
		document   reflect.Type
		projection reflect.Type
		path       string
		wantError  bool
	}{
		{name: "matching_named_type", document: reflect.TypeFor[namedString](), projection: reflect.TypeFor[namedString]()},
		{name: "matching_pointer", document: reflect.TypeFor[*namedString](), projection: reflect.TypeFor[*namedString]()},
		{name: "matching_slice", document: reflect.TypeFor[[]namedString](), projection: reflect.TypeFor[[]namedString]()},
		{name: "matching_map", document: reflect.TypeFor[map[namedString]namedString](), projection: reflect.TypeFor[map[namedString]namedString]()},
		{name: "json_number", document: reflect.TypeFor[json.Number](), projection: reflect.TypeFor[string](), wantError: true},
		{name: "named_type", document: reflect.TypeFor[namedString](), projection: reflect.TypeFor[otherString](), wantError: true},
		{name: "named_struct", document: reflect.TypeFor[namedRecord](), projection: reflect.TypeFor[otherRecord](), wantError: true},
		{name: "pointer_element", document: reflect.TypeFor[*namedString](), projection: reflect.TypeFor[*otherString](), wantError: true},
		{name: "slice_element", document: reflect.TypeFor[[]namedString](), projection: reflect.TypeFor[[]otherString](), wantError: true},
		{name: "array_element", document: reflect.TypeFor[[1]namedString](), projection: reflect.TypeFor[[1]otherString](), wantError: true},
		{name: "map_key", document: reflect.TypeFor[map[namedString]string](), projection: reflect.TypeFor[map[otherString]string](), wantError: true},
		{name: "map_value", document: reflect.TypeFor[map[string]namedString](), projection: reflect.TypeFor[map[string]otherString](), wantError: true},
		{name: "discarded_text", document: reflect.TypeFor[string](), projection: reflect.TypeFor[discardedDocumentText](), path: "Document.ExtractedText"},
		{name: "discarded_other_field", document: reflect.TypeFor[string](), projection: reflect.TypeFor[discardedDocumentText](), path: "Document.Title", wantError: true},
		{name: "discarded_named_text", document: reflect.TypeFor[namedString](), projection: reflect.TypeFor[discardedDocumentText](), path: "Document.ExtractedText", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			comparison := documentJSONComparison{visited: make(map[string]bool)}
			err := comparison.compare(tc.document, tc.projection, tc.path)
			if (err != nil) != tc.wantError {
				t.Fatalf("comparison error=%v, want error=%t", err, tc.wantError)
			}
		})
	}
}

func TestDocumentJSONComparisonRejectsIgnoredEmbeddedField(t *testing.T) {
	type embeddedIdentity struct{ Identity int }
	type document struct {
		embeddedIdentity `json:"-"`
	}
	type projection struct {
		Identity int
	}
	raw := []byte(`{"Identity":"not-an-int"}`)
	var full document
	var partial projection
	if err := json.Unmarshal(raw, &full); err != nil {
		t.Fatalf("document rejected the ignored field: %v", err)
	}
	if err := json.Unmarshal(raw, &partial); err == nil {
		t.Fatal("projection accepted an invalid field")
	}
	comparison := documentJSONComparison{visited: make(map[string]bool)}
	err := comparison.compareFields(
		reflect.TypeFor[document](),
		reflect.TypeFor[projection](),
		"Document",
	)
	if err == nil || !strings.Contains(err.Error(), "embeddedIdentity") {
		t.Fatalf("embedded field was not identified: %v", err)
	}
}

func TestDocumentJSONComparisonRejectsAnonymousFields(t *testing.T) {
	type embeddedIdentity struct{ Identity int }
	type document struct {
		Identity int
	}
	type projection struct {
		embeddedIdentity `json:"-"`
	}
	type nested struct {
		Identity *map[string][]struct{ embeddedIdentity }
	}
	type nestedDecoder struct {
		Value schemaEmbeddedDecoder
	}
	type recursive struct {
		Next *recursive
	}
	if err := rejectAnonymousDocumentFields(
		reflect.TypeFor[recursive](),
		"Document",
		make(map[reflect.Type]bool),
	); err != nil {
		t.Fatalf("recursive schema was rejected: %v", err)
	}
	for _, tc := range []struct {
		name       string
		document   reflect.Type
		projection reflect.Type
		field      string
	}{
		{name: "projection", document: reflect.TypeFor[document](), projection: reflect.TypeFor[projection](), field: "embeddedIdentity"},
		{name: "nested", document: reflect.TypeFor[nested](), projection: reflect.TypeFor[nested](), field: "embeddedIdentity"},
		{name: "nested_decoder", document: reflect.TypeFor[nestedDecoder](), projection: reflect.TypeFor[nestedDecoder](), field: "schemaDecoderIdentity"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			comparison := documentJSONComparison{visited: make(map[string]bool)}
			err := comparison.compareFields(tc.document, tc.projection, "Document")
			if err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("embedded field was not identified: %v", err)
			}
		})
	}
}

type schemaDecoderIdentity struct{ Identity int }

type schemaEmbeddedDecoder struct{ schemaDecoderIdentity }

func (*schemaEmbeddedDecoder) UnmarshalJSON([]byte) error {
	return nil
}

type schemaRootDecoder struct {
	Value string
}

func (*schemaRootDecoder) UnmarshalJSON([]byte) error {
	return nil
}

func TestDocumentJSONComparisonRejectsRootDecoder(t *testing.T) {
	type mirror struct {
		Value string
	}
	comparison := documentJSONComparison{visited: make(map[string]bool)}
	if err := comparison.compareFields(
		reflect.TypeFor[schemaRootDecoder](),
		reflect.TypeFor[mirror](),
		"Document",
	); err == nil {
		t.Fatal("root JSON decoder was accepted")
	}
}

func TestDocumentJSONComparisonChecksTagOptions(t *testing.T) {
	type reference struct {
		Value string `json:"value,omitempty"`
	}
	type changed struct {
		Value string `json:"value,string"`
	}
	comparison := documentJSONComparison{visited: make(map[string]bool)}
	if err := comparison.compareFields(
		reflect.TypeFor[reference](),
		reflect.TypeFor[reference](),
		"Document",
	); err != nil {
		t.Fatal(err)
	}
	if err := comparison.compareFields(
		reflect.TypeFor[reference](),
		reflect.TypeFor[changed](),
		"Document",
	); err == nil {
		t.Fatal("changed JSON tag options were accepted")
	}
}

func TestDocumentJSONComparisonDistinguishesIgnoredAndDashNamedFields(t *testing.T) {
	type ignored struct {
		Value int `json:"-"`
	}
	dashNamed := reflect.StructOf([]reflect.StructField{{
		Name: "Value",
		Type: reflect.TypeFor[int](),
		Tag:  reflect.StructTag(`json:"-,omitempty"`),
	}})
	type empty struct{}
	comparison := documentJSONComparison{visited: make(map[string]bool)}
	if err := comparison.compareFields(
		reflect.TypeFor[ignored](),
		reflect.TypeFor[empty](),
		"Document",
	); err != nil {
		t.Fatalf("ignored field was included: %v", err)
	}
	if err := comparison.compareFields(dashNamed, dashNamed, "Document"); err != nil {
		t.Fatalf("matching dash-named field was rejected: %v", err)
	}
	if err := comparison.compareFields(
		dashNamed,
		reflect.TypeFor[empty](),
		"Document",
	); err == nil {
		t.Fatal("dash-named field was ignored")
	}
	var ignoredValue ignored
	raw := []byte(`{"-":"not-an-int"}`)
	if err := json.Unmarshal(raw, &ignoredValue); err != nil {
		t.Fatalf("ignored field rejected invalid input: %v", err)
	}
	if err := json.Unmarshal(raw, reflect.New(dashNamed).Interface()); err == nil {
		t.Fatal("dash-named field accepted invalid input")
	}
}

type documentJSONComparison struct {
	visited map[string]bool
}

func (comparison documentJSONComparison) compare(
	document, projection reflect.Type,
	path string,
) error {
	comparison.visited[path] = true
	if path == "Document.ExtractedText" &&
		document == reflect.TypeFor[string]() &&
		projection == reflect.TypeFor[discardedDocumentText]() {
		return nil
	}
	if document != projection {
		return fmt.Errorf("%s: type %s differs from %s", path, document, projection)
	}
	if hasJSONDecodeMethod(document) {
		return nil
	}
	switch document.Kind() {
	case reflect.Struct:
		return comparison.compareFields(document, projection, path)
	case reflect.Array:
		fallthrough
	case reflect.Slice, reflect.Pointer:
		return comparison.compare(document.Elem(), projection.Elem(), path+"[]")
	case reflect.Map:
		if err := comparison.compare(document.Key(), projection.Key(), path+" key"); err != nil {
			return err
		}
		return comparison.compare(document.Elem(), projection.Elem(), path+" value")
	}
	return nil
}

func hasJSONDecodeMethod(value reflect.Type) bool {
	return value.Implements(reflect.TypeFor[json.Unmarshaler]()) ||
		reflect.PointerTo(value).Implements(reflect.TypeFor[json.Unmarshaler]()) ||
		value.Implements(reflect.TypeFor[encoding.TextUnmarshaler]()) ||
		reflect.PointerTo(value).Implements(reflect.TypeFor[encoding.TextUnmarshaler]())
}

func (comparison documentJSONComparison) compareFields(
	document, projection reflect.Type,
	path string,
) error {
	if err := rejectAnonymousDocumentFields(
		document,
		path,
		make(map[reflect.Type]bool),
	); err != nil {
		return err
	}
	if err := rejectAnonymousDocumentFields(
		projection,
		path,
		make(map[reflect.Type]bool),
	); err != nil {
		return err
	}
	if document != projection &&
		(hasJSONDecodeMethod(document) || hasJSONDecodeMethod(projection)) {
		return fmt.Errorf("%s: custom JSON type differs", path)
	}
	documentFields := visibleDocumentJSONFields(document)
	projectionFields := visibleDocumentJSONFields(projection)
	if len(documentFields) != len(projectionFields) {
		return fmt.Errorf(
			"%s: field count %d differs from %d",
			path,
			len(documentFields),
			len(projectionFields),
		)
	}
	for name, field := range documentFields {
		mirror, found := projectionFields[name]
		if !found {
			return fmt.Errorf("%s: field %s is missing", path, name)
		}
		if field.Tag.Get("json") != mirror.Tag.Get("json") {
			return fmt.Errorf("%s.%s: JSON tag differs", path, name)
		}
		if err := comparison.compare(field.Type, mirror.Type, path+"."+name); err != nil {
			return err
		}
	}
	return nil
}

func rejectAnonymousDocumentFields(
	record reflect.Type,
	path string,
	visited map[reflect.Type]bool,
) error {
	if visited[record] {
		return nil
	}
	visited[record] = true
	switch record.Kind() {
	case reflect.Array, reflect.Pointer, reflect.Slice:
		return rejectAnonymousDocumentFields(record.Elem(), path+"[]", visited)
	case reflect.Map:
		if err := rejectAnonymousDocumentFields(record.Key(), path+" key", visited); err != nil {
			return err
		}
		return rejectAnonymousDocumentFields(record.Elem(), path+" value", visited)
	case reflect.Struct:
		for index := 0; index < record.NumField(); index++ {
			field := record.Field(index)
			fieldPath := path + "." + field.Name
			if field.Anonymous {
				return fmt.Errorf("%s: anonymous field is not supported", fieldPath)
			}
			if err := rejectAnonymousDocumentFields(field.Type, fieldPath, visited); err != nil {
				return err
			}
		}
	}
	return nil
}

func visibleDocumentJSONFields(record reflect.Type) map[string]reflect.StructField {
	fields := make(map[string]reflect.StructField)
	for index := 0; index < record.NumField(); index++ {
		field := record.Field(index)
		if !field.IsExported() {
			continue
		}
		if field.Tag.Get("json") != "-" {
			fields[field.Name] = field
		}
	}
	return fields
}
