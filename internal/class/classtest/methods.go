package classtest

import "github.com/3xDevOps/cloudfield/internal/class"

// Methods is the class of every state-changing method the Assistant may
// call, and of the restricted methods it is not offered.
var Methods = map[string]class.Row{
	"question.answer":     {Class: class.Plain, Classify: class.Answer},
	"run.input.respond":   {Class: class.Plain, Classify: class.Respond},
	"run.inject":          {Class: class.Plain, Classify: class.OnTarget},
	"run.room.post":       {Class: class.Plain, Classify: class.RoomPost},
	"run.launch":          {Class: class.Plain, Classify: class.Launch},
	"run.relaunch":        {Class: class.Plain, Classify: class.Relaunch},
	"run.resume":          {Class: class.Plain, Classify: class.Relaunch},
	"run.pause":           {Class: class.Plain, Classify: class.OnTarget},
	"run.mode.switch":     {Class: class.Plain, Classify: class.ModeSwitch},
	"run.kill":            {Class: class.Irreversible, Classify: class.OnTarget},
	"run.close":           {Class: class.Plain, Classify: class.Close},
	"run.archive":         {Class: class.Plain, Classify: class.OnTarget},
	"run.pr.create":       {Class: class.Plain, Classify: class.OnTarget},
	"run.pr.merge":        {Class: class.Irreversible},
	"watch.create":        {Class: class.Plain, Classify: class.Watch},
	"watch.update":        {Class: class.Plain, Classify: class.Watch},
	"watch.delete":        {Class: class.Plain},
	"memory.add":          {Class: class.Teammate},
	"template.launch":     {Class: class.Authority, Restricted: true},
	"env.save":            {Class: class.Authority, Restricted: true},
	"launch_defaults.set": {Class: class.Authority, Restricted: true},
	"run.protect":         {Class: class.Authority, Restricted: true},
	"run.handoff":         {Class: class.Teammate, Restricted: true},
	"run.adopt":           {Class: class.Teammate, Restricted: true},
	"run.review":          {Class: class.Authority, Restricted: true},
	"run.discard":         {Class: class.Irreversible, Restricted: true},
	"memory.pin":          {Class: class.Teammate, Restricted: true},
	"memory.unpin":        {Class: class.Teammate, Restricted: true},
	"assistant.remember":  {Class: class.Authority, Restricted: true},
	"assistant.forget":    {Class: class.Authority, Restricted: true},
}
