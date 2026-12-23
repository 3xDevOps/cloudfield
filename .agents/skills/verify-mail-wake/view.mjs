export const title = "Mail wake: one session, its inbox --wait call and the server's wake";

const inbox = {
  none: "No inbox call",
  begun: "Inbox call starting",
  read1: "Inbox call registered",
  read2: "Inbox call registered",
  sleep: "Inbox call waiting",
  read3: "Inbox call reading after its wait",
  returning: "Inbox call returning",
  "released-ok": "Inbox call returning",
  "released-error": "Inbox call returning",
  responding: "Inbox call answered",
};

const wake = {
  idle: "No wake running",
  list: "Wake reading unread mail",
  unwoken: "Wake reading unread mail",
  admit: "Wake waiting for admission",
  prompt: "Wake holding the inbox admission lock",
  mark: "Wake marking mail woken",
};

const readInTurn = (v) => (v.readIds.length > 0 && v.readWr && v.normal.includes(v.readTurn) ? v.readIds : []);

const mail = (v) => {
  const settled = [...v.prompted, ...readInTurn(v)];
  const owed = v.unread.filter((m) => !settled.includes(m));
  if (owed.length === 0) return v.unsent.length > 0 ? "Not sent yet" : "No mail owed a wake";
  if (owed.some((m) => v.woken.includes(m))) return "Unread mail marked woken, never prompted or read in a turn";
  return "Unread mail owed a wake";
};

export const state = (v) => ({
  Session: `${v.kind === "codex" ? "Codex" : "Enhanced"}, ${v.turn === 0 ? "idle" : "in a turn"}`,
  Mail: mail(v),
  "Inbox call": inbox[v.cpc],
  Wake: wake[v.wpc],
});

const steps = {
  SendAppend: "another session's message is stored",
  SendWakeInbox: "the send offers a wake",
  TurnStarts: "a turn starts",
  RefusalsEnd: "the count of refused turns starts again",
  MailOwedAgain: "the server forgets which mail it marked woken",
  InboxBegins: "the agent runs inbox --wait",
  InboxRegister: "the inbox call registers",
  InboxWaitEnds: "the wait ends on mail or its timer",
  InboxCancelled: "the inbox caller goes away",
  InboxReturns: "the inbox call finishes its result",
  InboxFails: "the inbox call fails after its read",
  InboxResponseLost: "the response is lost",
  WakeStartSpawned: "a wake starts",
  WakeStartSweep: "a sweep or turn end starts a wake",
  WakeUnwoken: "the wake checks what is neither woken nor read in a turn",
  WakeRefused: "admission refuses the wake",
  WakeAdmitted: "admission runs the wake",
  WakePromptFails: "the prompt fails",
  Done: null,
};

const count = (n) => (n === 1 ? "1 message" : `${n} messages`);

const reads = new Set(["InboxFirstRead", "InboxSecondRead", "InboxLastRead"]);

export const step = (action, from, to) => {
  if (reads.has(action)) {
    const acked = from.tokenHeld && !to.tokenHeld ? "acknowledges the last batch and " : "";
    const left = to.unread.length - to.pending.length;
    return `the inbox call ${acked}reads ${count(to.pending.length)}` + (left > 0 && to.pending.length > 0 ? `, leaving ${count(left)} unread` : "");
  }
  if (action === "InboxRelease") {
    return from.cpc === "released-ok" ? `the inbox call returns ${count(from.pending.length)}` : "the inbox call returns an error and no messages";
  }
  if (action === "InboxResponds") {
    if (to.readIds.length === 0) return "the agent gets the response after its turn changed";
    return to.readTurn === 0 ? "the agent gets the response, with no turn in flight" : "the agent gets the response in the turn it began in";
  }
  if (action === "TurnEnds" && (to.refusing && !from.refusing || to.refusedMail.length > from.refusedMail.length)) return "the model provider refuses the turn";
  if (action === "TurnEnds") return to.normal.includes(from.turn) ? "the turn ends with end_turn" : "the turn is cancelled or fails";
  if (action === "WakeMark") return from.cleared ? "the wake leaves the mail unmarked: the refusals ended meanwhile" : "the wake marks the mail woken";
  if (action === "WakeList") return `the wake lists ${count(to.ids.length)} unread`;
  if (action === "WakePrompt") {
    return from.reading ? "the wake sees the inbox call and writes no mail prompt" : "the wake writes its mail prompt";
  }
  return steps[action];
};
