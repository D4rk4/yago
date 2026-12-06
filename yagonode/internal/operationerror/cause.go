package operationerror

import "errors"

func Only(err, target error) bool {
	if multiple, ok := err.(interface{ Unwrap() []error }); ok {
		causes := multiple.Unwrap()
		for _, cause := range causes {
			if !Only(cause, target) {
				return false
			}
		}

		return len(causes) > 0
	}
	if cause := errors.Unwrap(err); cause != nil {
		return Only(cause, target)
	}

	return target != nil && errors.Is(err, target)
}
