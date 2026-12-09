package main

import (
	"errors"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func init() {
	register(command{
		name:  "device",
		short: "list or revoke the devices members signed in with through an edge",
		usage: "cloudfield device list\n" +
			"cloudfield device revoke <device-id>",
		example: "cloudfield device list",
		run:     runDevice,
	})
}

func runDevice(args []string) error {
	const usage = "usage: cloudfield device <list|revoke <device-id>>"
	if len(args) < 1 {
		return errors.New(named(usage))
	}
	switch {
	case args[0] == "list" && len(args) == 1:
		return deviceList()
	case args[0] == "revoke" && len(args) == 2:
		return deviceChange(protocol.MethodMemberDeviceRevoke, protocol.MemberDeviceRevokeParams{DeviceID: args[1]}, "revoked")
	}
	return errors.New(named(usage))
}

// deviceList prints your devices, or every member's for an admin.
func deviceList() error {
	return withControl(func(c *protocol.Client) error {
		var res protocol.MemberDeviceListResult
		if err := c.Call(protocol.MethodMemberDeviceList, struct{}{}, &res); err != nil {
			return err
		}
		return printDevices(res.Devices)
	})
}

// printDevices lists devices with the edge account each signed in as.
func printDevices(devices []protocol.Device) error {
	tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tMEMBER\tACCOUNT\tLABEL\tSTATUS\tKEY\tLAST SEEN")
	for _, d := range devices {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s %s\t%s\t%s\t%s\t%s\n",
			d.ID, d.MemberID, d.Provider, d.Account, d.Label, d.Status, d.Fingerprint, d.LastSeenAt)
	}
	return tw.Flush()
}

func deviceChange(method string, params any, verb string) error {
	return withControl(func(c *protocol.Client) error {
		var res protocol.MemberDeviceResult
		if err := c.Call(method, params, &res); err != nil {
			return err
		}
		fmt.Printf("%s device %s %q of member %s\n", verb, res.Device.ID, res.Device.Label, res.Device.MemberID)
		if res.SlackMessageError != "" {
			fmt.Println("slack last message failed: " + visible(res.SlackMessageError))
		}
		return nil
	})
}
