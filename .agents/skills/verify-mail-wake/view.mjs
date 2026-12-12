export const title = "Mail wake: one session, its inbox --wait call and the server's wake";

const inbox = {
  none: "No inbox call",
  read1: "Inbox call registered",
  read2: "Inbox call registered",
  sleep: "Inbox call waiting",
  read3: "Inbox call reading after its wait",
  returning: "Inbox call returning",
  "released-ok": "Inbox call returning",
  "released-error": "Inbox call returning",
};

const wake = {
  idle: "No wake running",
  list: "Wake reading unread mail",
  unwoken: "Wake reading unread mail",
  admit: "Wake waiting for admission",
  prompt: "Wake holding the inbox admission lock",
  mark: "Wake marking mail woken",
};

const mail = (v) => {
  const unread = v.unread.filter((m) => !v.handed.includes(m));
  if (unread.length === 0) return v.unsent.length > 0 ? "Not sent yet" : "All mail handed to the agent";
  if (unread.some((m) => v.woken.includes(m))) return "Unread mail marked woken, never handed";
  return "Unread mail owed a wake";
};

export const state = (v) => ({ Mail: mail(v), "Inbox call": inbox[v.cpc], Wake: wake[v.wpc] });

const steps = {
  SendAppend: "another session's message is stored",
  SendWakeInbox: "the send offers a wake",
  InboxRegister: "the agent runs inbox --wait",
  InboxFirstRead: "the inbox call reads its mail",
  InboxSecondRead: "the inbox call reads its mail",
  InboxWaitEnds: "the wait ends on mail or its timer",
  InboxCancelled: "the inbox caller goes away",
  InboxLastRead: "the inbox call reads its mail",
  InboxReturns: "the inbox call finishes its result",
  InboxFails: "the inbox call fails after its read",
  InboxRelease: "the inbox call returns",
  WakeStartSpawned: "a wake starts",
  WakeStartSweep: "a sweep or turn end starts a wake",
  WakeList: "the wake lists unread mail",
  WakeUnwoken: "the wake checks what is not yet woken",
  WakeRefused: "admission refuses the wake",
  WakeAdmitted: "admission runs the wake",
  WakePromptFails: "the prompt fails",
  WakeMark: "the wake marks the mail woken",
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
  if (action === "WakeList") return `the wake lists ${count(to.ids.length)} unread`;
  if (action === "WakePrompt") {
    return from.reading ? "the wake sees the inbox call and writes no prompt" : "the wake writes its prompt";
  }
  return steps[action];
};
