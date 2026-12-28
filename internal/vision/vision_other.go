//go:build !(darwin && arm64)

package vision

import "context"

const platformSupported = false

func recognizeSync(context.Context, []byte, string) ([]Text, error) {
	return nil, ErrUnsupported
}
