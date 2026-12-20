package adminpb

import (
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// PathRoute.rewrite was never read, so it was removed and its number and name
// are reserved to keep them from being reused by accident.
func TestPathRouteReservesRemovedRewriteField(t *testing.T) {
	desc := (&PathRoute{}).ProtoReflect().Descriptor()

	if field := desc.Fields().ByName("rewrite"); field != nil {
		t.Errorf("PathRoute still has field %q", field.Name())
	}
	if field := desc.Fields().ByNumber(4); field != nil {
		t.Errorf("PathRoute field number 4 is used by %q, want reserved", field.Name())
	}
	if !desc.ReservedRanges().Has(protoreflect.FieldNumber(4)) {
		t.Error("PathRoute field number 4 is not reserved")
	}
	if !desc.ReservedNames().Has(protoreflect.Name("rewrite")) {
		t.Error("PathRoute field name \"rewrite\" is not reserved")
	}
}
