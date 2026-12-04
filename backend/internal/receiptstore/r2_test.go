package receiptstore

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
)

func TestNewR2ObjectStore_ChecksumsOnlyWhenRequired(t *testing.T) {
	r, err := NewR2ObjectStore(context.Background(), "acct", "key", "secret", "bucket")
	if err != nil {
		t.Fatal(err)
	}
	o := r.client.Options()
	if o.RequestChecksumCalculation != aws.RequestChecksumCalculationWhenRequired ||
		o.ResponseChecksumValidation != aws.ResponseChecksumValidationWhenRequired {
		t.Fatalf("checksum modes: %v %v", o.RequestChecksumCalculation, o.ResponseChecksumValidation)
	}
	if !o.UsePathStyle || o.Region != "auto" {
		t.Fatalf("path-style=%v region=%q", o.UsePathStyle, o.Region)
	}
}
