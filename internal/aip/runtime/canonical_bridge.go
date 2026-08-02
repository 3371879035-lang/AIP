package runtime

import "reasonix/internal/aip/contract"

func contractCanonicalJSON(value any) ([]byte, error) {
	return contract.CanonicalJSON(value)
}
