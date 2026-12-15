package protocol

// MethodDailyRoomMessage reads one room message whole, for the card of a
// run.room.resolve or run.room.take_back. It changes nothing.
const MethodDailyRoomMessage = "daily.room.message"

type DailyRoomMessageParams struct {
	MessageID string `json:"message_id"`
}

type DailyRoomMessageResult struct {
	Message RoomMessage `json:"message"`
}
