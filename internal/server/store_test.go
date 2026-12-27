package server

import "github.com/3xDevOps/cloudfield/internal/store/storetest"

func init() { openStore, openDurableStore = storetest.Open, storetest.OpenDurable }
