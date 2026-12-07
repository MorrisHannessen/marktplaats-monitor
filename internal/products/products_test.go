package products

import (
	"errors"
	"slices"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

func duplicateOn(t *testing.T, index int, keyPattern bson.D) mongo.BulkWriteError {
	t.Helper()
	raw, err := bson.Marshal(bson.D{{Key: "code", Value: codeDuplicateKey}, {Key: "keyPattern", Value: keyPattern}})
	if err != nil {
		t.Fatal(err)
	}
	return mongo.BulkWriteError{WriteError: mongo.WriteError{Index: index, Code: codeDuplicateKey, Raw: raw}}
}

func TestSplitWriteErrors(t *testing.T) {
	onID := bson.D{{Key: "_id", Value: 1}}
	validation := mongo.BulkWriteError{WriteError: mongo.WriteError{Index: 1, Code: 121}}
	tests := []struct {
		name           string
		err            func(t *testing.T) error
		wantDuplicates []int
		wantFailed     []int
		wantOK         bool
	}{
		{name: "not a bulk write error", err: func(*testing.T) error { return errors.New("network") }},
		{
			name: "duplicate _id",
			err: func(t *testing.T) error {
				return mongo.BulkWriteException{WriteErrors: []mongo.BulkWriteError{duplicateOn(t, 0, onID), duplicateOn(t, 3, onID)}}
			},
			wantDuplicates: []int{0, 3}, wantOK: true,
		},
		{
			name: "duplicate _id known only from the message",
			err: func(*testing.T) error {
				return mongo.BulkWriteException{WriteErrors: []mongo.BulkWriteError{{WriteError: mongo.WriteError{Index: 2, Code: codeDuplicateKey,
					Message: `E11000 duplicate key error collection: monitor.listings index: _id_ dup key: { _id: "m1" }`}}}}
			},
			wantDuplicates: []int{2}, wantOK: true,
		},
		{
			name: "duplicate on another unique index is a failure",
			err: func(t *testing.T) error {
				return mongo.BulkWriteException{WriteErrors: []mongo.BulkWriteError{duplicateOn(t, 0, bson.D{{Key: "url", Value: 1}})}}
			},
			wantFailed: []int{0}, wantOK: true,
		},
		{
			name: "a validation failure among duplicates keeps both",
			err: func(t *testing.T) error {
				return mongo.BulkWriteException{WriteErrors: []mongo.BulkWriteError{duplicateOn(t, 0, onID), validation}}
			},
			wantDuplicates: []int{0}, wantFailed: []int{1}, wantOK: true,
		},
		{
			name: "write concern error",
			err: func(t *testing.T) error {
				return mongo.BulkWriteException{WriteErrors: []mongo.BulkWriteError{duplicateOn(t, 0, onID)}, WriteConcernError: &mongo.WriteConcernError{Code: 64}}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			duplicates, failed, ok := splitWriteErrors(tt.err(t))
			var failedAt []int
			for _, f := range failed {
				failedAt = append(failedAt, f.Index)
			}
			if ok != tt.wantOK || !slices.Equal(duplicates, tt.wantDuplicates) || !slices.Equal(failedAt, tt.wantFailed) {
				t.Errorf("splitWriteErrors() = %v, %v, %v; want %v, %v, %v", duplicates, failedAt, ok, tt.wantDuplicates, tt.wantFailed, tt.wantOK)
			}
		})
	}
}

func TestBatchError(t *testing.T) {
	validation := mongo.WriteError{Code: 121, Message: "Document failed validation"}
	var err error = &BatchError[string]{Failed: []ItemError[string]{{ID: "x1", Err: validation}, {ID: "x2", Err: ErrNotFound}}}
	var batchErr *BatchError[string]
	if !errors.As(err, &batchErr) || !slices.Equal(batchErr.IDs(), []string{"x1", "x2"}) {
		t.Fatalf("errors.As(%v) = %v, want the failed IDs x1 and x2", err, batchErr)
	}
	if !hasErrorCode(err, 121) || !errors.Is(err, ErrNotFound) {
		t.Errorf("errors.As/Is do not see the item errors of %v", err)
	}
	if got, want := err.Error(), "2 items not stored, first x1: Document failed validation"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	one := &BatchError[int64]{Failed: []ItemError[int64]{{ID: 7, Err: ErrNotFound}}}
	if got, want := one.Error(), "item 7 not stored: not found"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

func TestLastByKey(t *testing.T) {
	type item struct {
		key   string
		value int
	}
	got := lastByKey([]item{{"a", 1}, {"b", 2}, {"a", 3}, {"c", 4}, {"b", 5}}, func(i item) string { return i.key })
	want := []item{{"a", 3}, {"c", 4}, {"b", 5}}
	if !slices.Equal(got, want) {
		t.Errorf("lastByKey() = %v, want %v", got, want)
	}
}
