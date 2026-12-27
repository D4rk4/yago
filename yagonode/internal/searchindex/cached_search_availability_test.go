package searchindex

import (
	"context"
	"reflect"
	"sync/atomic"
	"testing"
)

func TestCloneResultSetCopiesEveryField(t *testing.T) {
	var input SearchResultSet
	fields := reflect.ValueOf(&input).Elem()
	for index := range fields.NumField() {
		field := fields.Field(index)
		if !field.CanSet() {
			t.Fatalf("result field %s cannot be populated", fields.Type().Field(index).Name)
		}
		switch field.Kind() {
		case reflect.Bool:
			field.SetBool(true)
		case reflect.Int:
			field.SetInt(1)
		case reflect.Slice:
			field.Set(reflect.MakeSlice(field.Type(), 1, 1))
		default:
			t.Fatalf("add a nonzero value for result field %s", fields.Type().Field(index).Name)
		}
	}
	cloned := cloneResultSet(input)
	if !reflect.DeepEqual(cloned, input) {
		t.Fatalf("clone = %#v, want %#v", cloned, input)
	}
}

func TestCachedSearchIndexPreservesLowerBoundOnHit(t *testing.T) {
	inner := &countingIndex{results: SearchResultSet{
		Results: []SearchResult{{URL: "https://example.test/one"}}, Total: 2, TotalLowerBound: true,
	}}
	cache := NewCachedSearchIndex(inner, 4)
	first := cachedSearch(t, cache, cachedRequest())
	second := cachedSearch(t, cache, cachedRequest())
	if !first.TotalLowerBound || !second.TotalLowerBound || inner.searches != 1 {
		t.Fatalf(
			"lower bounds = %t/%t, searches = %d",
			first.TotalLowerBound,
			second.TotalLowerBound,
			inner.searches,
		)
	}
}

func TestCachedSearchIndexRetriesPartialResults(t *testing.T) {
	inner := &countingIndex{results: SearchResultSet{
		Results: []SearchResult{
			{URL: "https://example.test/one"},
		},
		Total:           1,
		TotalLowerBound: true,
		Partial:         true,
	}}
	cache := NewCachedSearchIndex(inner, 4)
	first := cachedSearch(t, cache, cachedRequest())
	second := cachedSearch(t, cache, cachedRequest())
	if !first.Partial || !second.Partial || !second.TotalLowerBound || inner.searches != 2 {
		t.Fatalf("partial results = %#v/%#v, searches = %d", first, second, inner.searches)
	}
	inner.results.Partial = false
	inner.results.TotalLowerBound = false
	third := cachedSearch(t, cache, cachedRequest())
	fourth := cachedSearch(t, cache, cachedRequest())
	if third.Partial || fourth.Partial || third.TotalLowerBound || fourth.TotalLowerBound ||
		inner.searches != 3 {
		t.Fatalf("complete results = %#v/%#v, searches = %d", third, fourth, inner.searches)
	}
}

type availabilityFlightIndex struct {
	countingIndex
	calls atomic.Int32
	gate  chan struct{}
}

func (index *availabilityFlightIndex) Search(
	context.Context,
	SearchRequest,
) (SearchResultSet, error) {
	index.calls.Add(1)
	<-index.gate
	return index.results, nil
}

func TestCachedSearchIndexSharesAvailabilityAcrossFlight(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result SearchResultSet
	}{
		{"lower bound", SearchResultSet{Total: 1, TotalLowerBound: true}},
		{"partial", SearchResultSet{Total: 1, TotalLowerBound: true, Partial: true}},
		{"complete", SearchResultSet{Total: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inner := &availabilityFlightIndex{gate: make(chan struct{})}
			inner.results = tc.result
			cache := NewCachedSearchIndex(inner, 4)
			answers := make(chan cachedSearchAnswer, 2)
			for caller := range 2 {
				go func() {
					result, err := cache.Search(context.Background(), cachedRequest())
					answers <- cachedSearchAnswer{SearchResultSet: result, err: err}
				}()
				waitForFlightFollowers(t, cache, caller)
			}
			close(inner.gate)
			for range 2 {
				answer := <-answers
				if answer.err != nil || !reflect.DeepEqual(answer.SearchResultSet, tc.result) {
					t.Errorf("answer = %#v, want %#v", answer, tc.result)
				}
			}
			if inner.calls.Load() != 1 {
				t.Fatalf("inner searches = %d, want 1", inner.calls.Load())
			}
		})
	}
}
