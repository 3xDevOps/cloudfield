package server

import "github.com/cloudfield-ai/cloudfield/internal/store/storetest"

func init() { openStore, openDurableStore = storetest.Open, storetest.OpenDurable }
