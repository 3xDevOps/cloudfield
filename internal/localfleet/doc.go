// Package localfleet is a server as the fleet service of its own joined
// machines: it holds the operator's keys, issues each machine its
// certificate and its order to serve this server's one team, takes the
// machines' reports and inventories, and gives the server's placer the
// machine a session was stored for at its launch.
//
// A machine is known by the host connection its call arrived on: no call
// says which machine it is from and is believed.
package localfleet
