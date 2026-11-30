package network

import (
	"encoding/json"
	"errors"
	"reflect"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/floatingip"
)

func routeFinalizer[T any](op string) core.ScopedFinalizer[T] {
	return func(values []string, _ bool, exhausted bool, out **T, resultErr *error) {
		if exhausted {
			*out = nil
			return
		}
		raw, marshalErr := json.Marshal(*out)
		if marshalErr != nil || floatingip.Reflects(raw, values) || natValueReflectsCredentials(reflect.ValueOf(*out), values) {
			if *out != nil {
				*resultErr = errors.Join(*resultErr, ErrNotSettled)
			}
			*out = nil
			*resultErr = errors.Join(*resultErr, invalidInventory(op))
		}
		*resultErr = sanitizeServerError(*resultErr, values)
	}
}
