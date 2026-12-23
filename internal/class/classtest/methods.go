package classtest

import (
	"github.com/3xDevOps/cloudfield/internal/class"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// Methods is the class of every state-changing method the Assistant may
// call, and of the restricted methods it is not offered.
var Methods = map[string]class.Row{
	protocol.MethodQuestionAnswer:          {Class: class.Plain, Classify: class.Answer},
	protocol.MethodRunInputRespond:         {Class: class.Plain, Classify: class.Respond},
	protocol.MethodRunInject:               {Class: class.Plain, Classify: class.OnTarget},
	protocol.MethodRunRoomPost:             {Class: class.Plain, Classify: class.RoomPost},
	protocol.MethodRunLaunch:               {Class: class.Plain, Classify: class.Launch},
	protocol.MethodRunRelaunch:             {Class: class.Plain, Classify: class.Relaunch},
	protocol.MethodRunResume:               {Class: class.Plain, Classify: class.Relaunch},
	protocol.MethodRunStartElsewhere:       {Class: class.Plain, Classify: class.Relaunch},
	protocol.MethodRunPause:                {Class: class.Plain, Classify: class.OnTarget},
	protocol.MethodRunModeSwitch:           {Class: class.Plain, Classify: class.ModeSwitch},
	protocol.MethodRunKill:                 {Class: class.Irreversible, Classify: class.OnTarget},
	protocol.MethodRunClose:                {Class: class.Plain, Classify: class.Close},
	protocol.MethodRunArchive:              {Class: class.Plain, Classify: class.OnTarget},
	protocol.MethodRunPRCreate:             {Class: class.Plain, Classify: class.OnTarget},
	protocol.MethodRunPRMerge:              {Class: class.Irreversible, Classify: class.OnTarget},
	protocol.MethodWatchCreate:             {Class: class.Plain, Classify: class.WatchCreate},
	protocol.MethodWatchUpdate:             {Class: class.Plain, Classify: class.WatchUpdate},
	protocol.MethodWatchDelete:             {Class: class.Plain},
	protocol.MethodMemoryAdd:               {Class: class.Teammate},
	protocol.MethodTemplateLaunch:          {Class: class.Authority, Restricted: true},
	protocol.MethodEnvSave:                 {Class: class.Authority, Restricted: true},
	protocol.MethodLaunchDefaultsSet:       {Class: class.Authority, Restricted: true},
	protocol.MethodRunProtect:              {Class: class.Authority, Restricted: true},
	protocol.MethodRunHandoff:              {Class: class.Teammate, Restricted: true},
	protocol.MethodRunAdopt:                {Class: class.Teammate, Restricted: true},
	protocol.MethodRunReview:               {Class: class.Authority, Restricted: true},
	protocol.MethodRunDiscard:              {Class: class.Irreversible, Restricted: true},
	protocol.MethodMemoryPin:               {Class: class.Teammate, Restricted: true},
	protocol.MethodMemoryUnpin:             {Class: class.Teammate, Restricted: true},
	protocol.MethodAssistantRemember:       {Class: class.Authority, Restricted: true},
	protocol.MethodAssistantForget:         {Class: class.Authority, Restricted: true},
	protocol.MethodAssistantMyMemoryWrite:  {Class: class.Plain},
	protocol.MethodAssistantMyMemoryRetire: {Class: class.Plain},
	protocol.MethodAssistantPresent:        {Class: class.Plain},
}
