package agent

import (
	"encoding/json"
	"errors"
	"os"
)

// 确定性目录或来源拒绝不应被客户端当作临时连接故障自动重读。
var (
	ErrDSHCommandCatalogInvalid = errors.New("DSH command catalogue is invalid")
	ErrDSHCommandSourceRejected = errors.New("DSH command source was rejected")
)

type dshCommandReadError struct {
	kind  error
	cause error
}

func (e *dshCommandReadError) Error() string        { return e.cause.Error() }
func (e *dshCommandReadError) Unwrap() error        { return e.cause }
func (e *dshCommandReadError) Is(target error) bool { return target == e.kind }

func dshCommandSourceError(err error) error {
	return &dshCommandReadError{kind: ErrDSHCommandSourceRejected, cause: err}
}

func dshCommandCatalogError(err error) error {
	var syntax *json.SyntaxError
	var shape *json.UnmarshalTypeError
	if errors.As(err, &syntax) || errors.As(err, &shape) {
		return &dshCommandReadError{kind: ErrDSHCommandCatalogInvalid, cause: err}
	}
	return err
}

func dshCommandReadFailure(err error) error {
	if errors.Is(err, ErrDSHCommandCatalogInvalid) || errors.Is(err, ErrDSHCommandSourceRejected) {
		return err
	}
	if errors.Is(err, errDSHResponseEnvelopeInvalid) || errors.Is(err, errDSHResponseResultMissing) || errors.Is(err, errDSHResponseValueMissing) {
		return &dshCommandReadError{kind: ErrDSHCommandCatalogInvalid, cause: err}
	}
	if errors.Is(err, os.ErrPermission) || errors.Is(err, os.ErrNotExist) {
		return dshCommandSourceError(err)
	}
	var remote *dshRemoteError
	if errors.As(err, &remote) {
		switch remote.Code {
		case "session/not-found":
			return dshCommandSourceError(err)
		}
	}
	return dshCommandCatalogError(err)
}
