package errors

import stderrors "errors"

var (
	// ErrPoolEmpty is returned when Next is called on an empty pool.
	ErrPoolEmpty = stderrors.New("pool is empty")
)
