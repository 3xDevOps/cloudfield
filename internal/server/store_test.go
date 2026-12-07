package server

import "github.com/3xDevOps/cloudfield/internal/store/storetest"

func init() { openStore = storetest.Open }
