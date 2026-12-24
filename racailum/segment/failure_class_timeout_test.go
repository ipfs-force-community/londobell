package segment

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

// 被 HAMT 层包装的读块超时是传输故障，绝不能登记成永久洞；真正的缺块仍归 state。
func TestClassifyWrappedTimeoutIsTransport(t *testing.T) {
	for _, err := range []error{
		fmt.Errorf("failed to load hamt node: %w", context.DeadlineExceeded),
		errors.New("failed to load state tree: context deadline exceeded"),
		fmt.Errorf("failed to load hamt node: %w", context.Canceled),
	} {
		if class, recordable := classifyErr(err); class != FailureClassTransport || recordable {
			t.Errorf("%v => class=%s recordable=%v", err, class, recordable)
		}
	}
	if class, recordable := classifyErr(errors.New("failed to load hamt node: ipld: could not find x")); class != FailureClassState || !recordable {
		t.Errorf("缺块应归 state，得到 class=%s recordable=%v", class, recordable)
	}
}
