package httptransport

import (
	notebookdelivery "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/notebook/delivery/http"
	runtimedelivery "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/runtimesession/delivery/http"
)

// Псевдонимы различают встроенные HTTP-обработчики Workspace.
type (
	NotebookHandler = notebookdelivery.Handler
	RuntimeHandler  = runtimedelivery.Handler
)
