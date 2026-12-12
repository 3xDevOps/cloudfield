---------------------------- MODULE MailWake ----------------------------
(* The wake the server owes one session for its unread mail, while the
   session stays wakeable (Scheduler.Wakeable): an idle Enhanced session,
   or a Standard Codex session attached to its app-server. Each action
   names the code it stands for in internal/coord/mailbox.go,
   internal/coord/acp_wake.go and internal/store/coord.go. *)
EXTENDS Naturals, FiniteSets

CONSTANTS N,       \* messages other sessions send the run, numbered in send order
          Calls,   \* inbox --wait calls the run's agent makes, one at a time
          Sweeps,  \* wakeEnhanced calls not started by new mail: sweepEnhancedWakes, WakeIdle
          MarkWhileInboxReads
            \* TRUE is the code: wakeEnhanced marks the listed IDs woken
            \* after a callback that saw an inbox call and wrote no prompt.
            \* FALSE is no code: the shape a fix of the known break would
            \* have to match (SKILL.md, "The known break").

Msgs == 1..N

VARIABLES
  unsent,     \* messages not yet appended
  unread,     \* appended, unacknowledged: what ListUnackedRunMessageIDs lists
  announced,  \* appended messages whose wakeInbox ran
  handed,     \* messages the agent was given: in a wake prompt or an inbox result
  woken,      \* s.enhancedWoken[run]
  batch,      \* the outstanding batch: unread messages stamped with a delivery_token
  tokenHeld,  \* the agent holds that batch's ack token from a call that returned it
  consumers,  \* s.inboxConsumers[run]
  cpc,        \* where the agent's Service.Inbox call is
  pending,    \* the messages its latest DeliverRunMessages returned
  calls,      \* inbox calls left
  spawned,    \* wake goroutines wakeEnhancedLocked started that have not run
  sweeps,     \* sweep or WakeIdle calls of wakeEnhanced left
  wpc,        \* where the wakeEnhanced holding enhancedWakeLock is
  ids,        \* the unread IDs it listed
  reading     \* what its admission callback read of s.inboxConsumers[run] > 0

mailVars  == <<unsent, unread, announced, handed, woken, batch, tokenHeld>>
inboxVars == <<consumers, cpc, pending, calls>>
wakeVars  == <<spawned, sweeps, wpc, ids, reading>>
vars == <<mailVars, inboxVars, wakeVars>>

Init ==
  /\ unsent = Msgs /\ unread = {} /\ announced = {} /\ handed = {} /\ woken = {}
  /\ batch = {} /\ tokenHeld = FALSE
  /\ consumers = 0 /\ cpc = "none" /\ pending = {} /\ calls = Calls
  /\ spawned = 0 /\ sweeps = Sweeps /\ wpc = "idle" /\ ids = {} /\ reading = FALSE

\* wakeEnhanced holds inboxAdmissionLock from the start of its admission
\* callback to the end of its prompt.
admissionHeld == wpc = "prompt"

\* The oldest messages of S, at least one: batchFit cuts a batch at
\* store.RunMessageBatchBytes, so any non-empty prefix can be the batch.
Prefixes(S) == { {x \in S : x <= y} : y \in S }

Min(S) == CHOOSE x \in S : \A y \in S : x <= y

---------------------------------------------------------------------------
(* The sender: Service.sendMessage. *)

\* appendRunMessage: one store transaction. Messages are numbered in the
\* order they are stored, which is the batch order (created_at, rowid).
SendAppend ==
  /\ unsent # {}
  /\ unsent' = unsent \ {Min(unsent)}
  /\ unread' = unread \cup {Min(unsent)}
  /\ UNCHANGED <<announced, handed, woken, batch, tokenHeld, inboxVars, wakeVars>>

\* wakeInbox under s.mu: offerWakeLocked -> wakeEnhancedLocked starts a
\* wake goroutine unless an inbox call is consuming. The waiter channel it
\* closes only ends a sleep that InboxWaitEnds can end anyway.
SendWakeInbox(m) ==
  /\ m \in (Msgs \ unsent) \ announced
  /\ announced' = announced \cup {m}
  /\ spawned' = IF consumers > 0 THEN spawned ELSE spawned + 1
  /\ UNCHANGED <<unsent, unread, handed, woken, batch, tokenHeld, inboxVars, sweeps, wpc, ids, reading>>

---------------------------------------------------------------------------
(* The agent's inbox --wait: Service.Inbox with WaitSeconds > 0. *)

\* Service.waiter: under inboxAdmissionLock, then s.mu.
InboxRegister ==
  /\ cpc = "none" /\ calls > 0 /\ ~admissionHeld
  /\ consumers' = consumers + 1
  /\ cpc' = "read1"
  /\ UNCHANGED <<mailVars, pending, calls, wakeVars>>

\* DeliverRunMessages: one store transaction, after the batch acknowledged
\* (unread0, batch0). An outstanding batch is returned again, alone;
\* otherwise the oldest unread messages that fit are stamped as the batch.
\* A non-empty result ends the call's reads.
Deliver(unread0, batch0, next) ==
  \/ /\ batch0 # {}
     /\ batch' = batch0 /\ pending' = batch0 /\ cpc' = "returning"
  \/ /\ batch0 = {} /\ unread0 = {}
     /\ batch' = {} /\ pending' = {} /\ cpc' = next
  \/ /\ batch0 = {} /\ unread0 # {}
     /\ \E b \in Prefixes(unread0) : batch' = b /\ pending' = b
     /\ cpc' = "returning"

\* The first read passes the ack token the agent was given, or none
\* (ackBatch acknowledges the batch that token stamped).
InboxFirstRead ==
  /\ cpc = "read1"
  /\ \/ /\ tokenHeld
        /\ unread' = unread \ batch /\ tokenHeld' = FALSE
        /\ Deliver(unread \ batch, {}, "read2")
     \/ /\ unread' = unread /\ tokenHeld' = tokenHeld
        /\ Deliver(unread, batch, "read2")
  /\ UNCHANGED <<unsent, announced, handed, woken, consumers, calls, wakeVars>>

InboxSecondRead ==
  /\ cpc = "read2"
  /\ Deliver(unread, batch, "sleep")
  /\ UNCHANGED <<unsent, unread, announced, handed, woken, tokenHeld, consumers, calls, wakeVars>>

\* The select ends on the waiter channel or the timer.
InboxWaitEnds ==
  /\ cpc = "sleep" /\ cpc' = "read3"
  /\ UNCHANGED <<mailVars, consumers, pending, calls, wakeVars>>

\* The select ends on ctx.Done: the caller went away; no last read.
InboxCancelled ==
  /\ cpc = "sleep" /\ cpc' = "returning"
  /\ UNCHANGED <<mailVars, consumers, pending, calls, wakeVars>>

\* The read after the wait returns what it finds, empty or not.
InboxLastRead ==
  /\ cpc = "read3"
  /\ Deliver(unread, batch, "returning")
  /\ UNCHANGED <<unsent, unread, announced, handed, woken, tokenHeld, consumers, calls, wakeVars>>

\* After its last read Inbox looks up report bodies (GetCoordReport) and
\* counts the rest (CountUndeliveredRunMessages). It returns its result, or
\* an error and no messages when either fails or ctx is done.
InboxReturns ==
  /\ cpc = "returning" /\ cpc' = "released-ok"
  /\ UNCHANGED <<mailVars, consumers, pending, calls, wakeVars>>

InboxFails ==
  /\ cpc = "returning" /\ cpc' = "released-error"
  /\ UNCHANGED <<mailVars, consumers, pending, calls, wakeVars>>

\* The deferred releaseWaiter (under s.mu only), then the result reaches
\* the agent: on success the batch and its ack token.
InboxRelease ==
  /\ cpc \in {"released-ok", "released-error"}
  /\ consumers' = consumers - 1
  /\ handed' = IF cpc = "released-ok" THEN handed \cup pending ELSE handed
  /\ tokenHeld' = IF cpc = "released-ok" /\ pending # {} THEN TRUE ELSE tokenHeld
  /\ cpc' = "none" /\ pending' = {} /\ calls' = calls - 1
  /\ UNCHANGED <<unsent, unread, announced, woken, batch, wakeVars>>

---------------------------------------------------------------------------
(* Service.wakeEnhanced with typed false, under enhancedWakeLock. *)

WakeStartSpawned ==
  /\ wpc = "idle" /\ spawned > 0
  /\ spawned' = spawned - 1 /\ wpc' = "list"
  /\ UNCHANGED <<mailVars, inboxVars, sweeps, ids, reading>>

WakeStartSweep ==
  /\ wpc = "idle" /\ sweeps > 0
  /\ sweeps' = sweeps - 1 /\ wpc' = "list"
  /\ UNCHANGED <<mailVars, inboxVars, spawned, ids, reading>>

\* ListUnackedRunMessageIDs: one store call.
WakeList ==
  /\ wpc = "list" /\ ids' = unread /\ wpc' = "unwoken"
  /\ UNCHANGED <<mailVars, inboxVars, spawned, sweeps, reading>>

\* Service.unwoken under s.mu: fresh when a listed ID is not woken; woken
\* keeps only the listed IDs. Not fresh: return.
WakeUnwoken ==
  /\ wpc = "unwoken"
  /\ woken' = woken \cap ids
  /\ wpc' = IF ids \ woken # {} THEN "admit" ELSE "idle"
  /\ UNCHANGED <<unsent, unread, announced, handed, batch, tokenHeld, inboxVars, spawned, sweeps, ids, reading>>

\* WakeAdmission refuses: return without marking.
WakeRefused ==
  /\ wpc = "admit" /\ wpc' = "idle"
  /\ UNCHANGED <<mailVars, inboxVars, spawned, sweeps, ids, reading>>

\* WakeAdmission runs the callback: it takes inboxAdmissionLock and reads
\* s.inboxConsumers[run] > 0 under s.mu.
WakeAdmitted ==
  /\ wpc = "admit"
  /\ reading' = (consumers > 0)
  /\ wpc' = "prompt"
  /\ UNCHANGED <<mailVars, inboxVars, spawned, sweeps, ids>>

\* With an inbox call consuming, the callback writes no prompt and returns
\* nil. Otherwise Waker.Wake hands the prompt; a refusal
\* (domain.ErrPromptRefused) counts as handed. inboxAdmissionLock is
\* released.
WakePrompt ==
  /\ wpc = "prompt"
  /\ handed' = IF reading THEN handed ELSE handed \cup ids
  /\ wpc' = IF reading /\ ~MarkWhileInboxReads THEN "idle" ELSE "mark"
  /\ UNCHANGED <<unsent, unread, announced, woken, batch, tokenHeld, inboxVars, spawned, sweeps, ids, reading>>

\* Waker.Wake fails another way: return without marking.
WakePromptFails ==
  /\ wpc = "prompt" /\ ~reading
  /\ wpc' = "idle"
  /\ UNCHANGED <<mailVars, inboxVars, spawned, sweeps, ids, reading>>

\* markWokenLocked under s.mu.
WakeMark ==
  /\ wpc = "mark"
  /\ woken' = woken \cup ids
  /\ wpc' = "idle"
  /\ UNCHANGED <<unsent, unread, announced, handed, batch, tokenHeld, inboxVars, spawned, sweeps, ids, reading>>

\* Nothing left to happen in the bounds.
Done ==
  /\ unsent = {} /\ announced = Msgs
  /\ wpc = "idle" /\ spawned = 0 /\ sweeps = 0
  /\ cpc = "none" /\ calls = 0
  /\ UNCHANGED vars

Next ==
  \/ SendAppend \/ \E m \in Msgs : SendWakeInbox(m)
  \/ InboxRegister \/ InboxFirstRead \/ InboxSecondRead \/ InboxWaitEnds
  \/ InboxCancelled \/ InboxLastRead \/ InboxReturns \/ InboxFails \/ InboxRelease
  \/ WakeStartSpawned \/ WakeStartSweep \/ WakeList \/ WakeUnwoken
  \/ WakeRefused \/ WakeAdmitted \/ WakePrompt \/ WakePromptFails \/ WakeMark
  \/ Done

Spec == Init /\ [][Next]_vars

---------------------------------------------------------------------------

\* docs/coordination.md: "A session owes a wake while it has unread mail
\* that no wake has yet started a turn for." The code settles a message by
\* marking it woken. Once no inbox call is in flight that could still
\* return it, every woken unread message was handed to the agent.
WokenMailWasHanded ==
  cpc = "none" => (woken \cap unread) \subseteq handed

\* docs/coordination.md: "an earlier registered consumer keeps priority, but
\* a consumer registered after an admitted frame cannot revoke the
\* already-accepted wake"; acp_wake.go: "the admission lock orders this
\* against the wait's start". When a wake is about to write a prompt, no
\* inbox --wait call of the session is registered.
PromptNeverRacesInboxWait ==
  (wpc = "prompt" /\ ~reading) => consumers = 0

=============================================================================
