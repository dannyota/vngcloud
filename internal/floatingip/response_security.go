package floatingip

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"danny.vn/vngcloud/internal/core"
	"danny.vn/vngcloud/internal/jsonresponse"
	"danny.vn/vngcloud/internal/transport"
)

// MaxBody bounds security-group responses before capture or decoding.
const MaxBody = 8 << 20

type componentKey struct{}

// Credentials snapshots all credentials observed by the enclosing operation.
func Credentials(ctx context.Context) ([]string, error) {
	return transport.Credentials(ctx)
}

// ComponentQuote marks a quote whose complete totals must be validated.
func ComponentQuote(ctx context.Context) bool {
	value, _ := ctx.Value(componentKey{}).(bool)
	return value
}

// InvalidResponse withholds hostile response text while preserving its cause.
func InvalidResponse(op string, cause error) error {
	return &core.APIError{Operation: op, Code: "InvalidResponse", Message: "invalid floating IP response; body withheld", Err: cause}
}

// Reflects checks raw strings and JSON-decoded strings, including unknown keys.
func Reflects(raw []byte, values []string) bool {
	for _, v := range values {
		if v != "" && bytes.Contains(raw, []byte(v)) {
			return true
		}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	for {
		token, err := dec.Token()
		if err != nil {
			return err != io.EOF
		}
		if s, ok := token.(string); ok {
			for _, v := range values {
				if v != "" && strings.Contains(s, v) {
					return true
				}
			}
		}
	}
}

//nolint:revive // Documentation lives in docs/design/vserver-floating-ips-checks.md.
func ResponseContext(ctx context.Context) (context.Context, func([]byte) bool, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	ctx, unsafe := OperationContext(ctx)
	return ctx, unsafe, cancel
}

// OperationContext shares bounded credential history without changing operation deadlines.
func OperationContext(ctx context.Context) (context.Context, func([]byte) bool) {
	if transport.CredentialScopeOf(ctx) == nil {
		return ctx, func([]byte) bool { return true }
	}
	return ctx, func(raw []byte) bool {
		values, err := transport.Credentials(ctx)
		return err != nil || Reflects(raw, values)
	}
}

// ReadJSON applies the shared response bound before capture and checks raw data.
func ReadJSON(ctx context.Context, c *core.Client, req transport.Request, out any, unsafe func([]byte) bool) error {
	req.MaxBody = MaxBody
	req.Sensitive = true
	req.NoRedirect = true
	req.WithholdMessage = "security group response withheld"
	var raw json.RawMessage
	if err := c.DoJSON(ctx, req, &raw); err != nil {
		if errors.Is(err, transport.ErrBodyTooLarge) {
			return InvalidResponse(req.Operation, err)
		}
		return err
	}
	if unsafe(raw) || jsonresponse.ValidateStrict(raw, out) != nil || json.Unmarshal(raw, out) != nil {
		return InvalidResponse(req.Operation, nil)
	}
	return nil
}
