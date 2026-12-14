package config

import (
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/go-playground/validator/v10"
)

// Validator is implemented by config structs that need checks the `validate`
// tag cannot express, such as cross-field rules. Only the struct passed to
// UnmarshalKey is checked; it calls nested Validate methods itself if needed.
type Validator interface {
	Validate() error
}

var structValidator = newValidator()

func newValidator() *validator.Validate {
	v := validator.New(validator.WithRequiredStructEnabled())
	v.RegisterTagNameFunc(func(f reflect.StructField) string {
		name, _, _ := strings.Cut(f.Tag.Get(tagName), ",")
		switch name {
		case "-":
			return ""
		case "":
			return f.Name
		default:
			return name
		}
	})
	return v
}

// validate checks ptr (a pointer to the decoded struct) with tags, then with
// its Validate method. Field paths are reported relative to the config root
// (prefixed with key); values are never included so secrets do not leak.
func validate(key string, ptr any) error {
	if err := structValidator.Struct(ptr); err != nil {
		var fieldErrs validator.ValidationErrors
		if !errors.As(err, &fieldErrs) {
			return fmt.Errorf("%w: %w", ErrValidation, err)
		}
		msgs := make([]string, 0, len(fieldErrs))
		for _, fe := range fieldErrs {
			// Namespace is "Type.a.b"; drop the root type name.
			_, field, _ := strings.Cut(fe.Namespace(), ".")
			if key != "" {
				field = key + "." + field
			}
			rule := fe.Tag()
			if fe.Param() != "" {
				rule += "=" + fe.Param()
			}
			msgs = append(msgs, fmt.Sprintf("%s: %s", field, rule))
		}
		return fmt.Errorf("%w: %s", ErrValidation, strings.Join(msgs, "; "))
	}

	cv, ok := ptr.(Validator)
	if !ok {
		cv, ok = reflect.ValueOf(ptr).Elem().Interface().(Validator)
	}
	if ok {
		if err := cv.Validate(); err != nil {
			if key != "" {
				return fmt.Errorf("%w: %s: %w", ErrValidation, key, err)
			}
			return fmt.Errorf("%w: %w", ErrValidation, err)
		}
	}
	return nil
}
