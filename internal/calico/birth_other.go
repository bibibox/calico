//go:build !darwin

package calico

import (
	"os"
	"time"
)

func birthTime(fi os.FileInfo) time.Time { return time.Time{} }
