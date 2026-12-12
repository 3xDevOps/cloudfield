---------------------------- MODULE MailWake ----------------------------
(* The wake the server owes one session for its unread mail, while the
   session stays wakeable (Scheduler.Wakeable): an idle Enhanced session,
   or a Standard Codex session attached to its app-server. Each action
   names the code it stands for in internal/coord/mailbox.go and
   internal/coord/acp_wake.go. *)
EXTENDS Naturals, FiniteSets

CONSTANTS Msgs,    \* messages other sessions send the run
          Calls,   \* inbox --wait calls the run's agent makes, one at a time
          Sweeps,  \* wakeEnhanced calls not started by new mail: sweepEnhancedWakes, WakeIdle
          MarkWhileInboxReads
            \* TRUE is the code: wakeEnhanced marks the listed IDs woken
            \* after a callback that saw an inbox call and wrote no prompt.
            \* FALSE is no code: the shape a fix of the known break would
            \* have to match (SKILL.md, "The known break").

VARIABLES
  unsent,     \* messages not yet appended
  unread,     \* appended, unacknowledged: what ListUnackedRunMessageIDs lists
  announced,  \* appended messages whose wakeInbox ran
  handed,     \* messages the agent was given: in a wake prompt or an inbox result
  woken,      \* s.enhancedWoken[run]
  consumers,  \* s.inboxConsumers[run]
  spawned,    \* wake goroutines wakeEnhancedLocked started that have not run
  sweeps,     \* sweep or WakeIdle calls of wakeEnhanced left
  cpc,        \* where the agent's Service.Inbox call is
  calls,      \* inbox calls left
  wpc,        \* where the wakeEnhanced holding enhancedWakeLock is
  ids,        \* the unread IDs it listed
  reading     \* what its admission callback read of s.inboxConsumers[run] > 0

mailVars  == <<unsent, unread, announced, handed, woken>>
inboxVars == <<consumers, cpc, calls>>
wakeVars  == <<spawned, sweeps, wpc, ids, reading>>
vars == <<mailVars, inboxVars, wakeVars>>

Init ==
  /\ unsent = Msgs /\ unread = {} /\ announced = {} /\ handed = {} /\ woken = {}
  /\ consumers = 0 /\ cpc = "none" /\ calls = Calls
  /\ spawned = 0 /\ sweeps = Sweeps /\ wpc = "idle" /\ ids = {} /\ reading = FALSE

\* wakeEnhanced holds inboxAdmissionLock from the start of its admission
\* callback to the end of its prompt.
admissionHeld == wpc = "prompt"

---------------------------------------------------------------------------
(* The sender: Service.sendMessage. *)

\* appendRunMessage: one store transaction.
SendAppend(m) ==
  /\ m \in unsent
  /\ unsent' = unsent \ {m}
  /\ unread' = unread \cup {m}
  /\ UNCHANGED <<announced, handed, woken, inboxVars, wakeVars>>

\* wakeInbox under s.mu: offerWakeLocked -> wakeEnhancedLocked starts a
\* wake goroutine unless an inbox call is consuming. The waiter channel it
\* closes only ends a sleep that InboxWaitEnds can end anyway.
SendWakeInbox(m) ==
  /\ m \in unread \ announced
  /\ announced' = announced \cup {m}
  /\ spawned' = IF consumers > 0 THEN spawned ELSE spawned + 1
  /\ UNCHANGED <<unsent, unread, handed, woken, inboxVars, sweeps, wpc, ids, reading>>

---------------------------------------------------------------------------
(* The agent's inbox --wait: Service.Inbox with WaitSeconds > 0. *)

\* Service.waiter: under inboxAdmissionLock, then s.mu.
InboxRegister ==
  /\ cpc = "none" /\ calls > 0 /\ ~admissionHeld
  /\ consumers' = consumers + 1
  /\ cpc' = "read1"
  /\ UNCHANGED <<mailVars, calls, wakeVars>>

\* DeliverRunMessages: one store call. A non-empty batch is returned.
Deliver(next) ==
  /\ handed' = handed \cup unread
  /\ cpc' = IF unread # {} THEN "release" ELSE next
  /\ UNCHANGED <<unsent, unread, announced, woken, consumers, calls, wakeVars>>

InboxFirstRead  == cpc = "read1" /\ Deliver("read2")
InboxSecondRead == cpc = "read2" /\ Deliver("sleep")

\* The select ends on the waiter channel or the timer.
InboxWaitEnds ==
  /\ cpc = "sleep" /\ cpc' = "read3"
  /\ UNCHANGED <<mailVars, consumers, calls, wakeVars>>

\* The select ends on ctx.Done: the caller went away; no last read.
InboxCancelled ==
  /\ cpc = "sleep" /\ cpc' = "release"
  /\ UNCHANGED <<mailVars, consumers, calls, wakeVars>>

\* The read after the wait returns what it finds, empty or not.
InboxLastRead ==
  /\ cpc = "read3"
  /\ handed' = handed \cup unread
  /\ cpc' = "release"
  /\ UNCHANGED <<unsent, unread, announced, woken, consumers, calls, wakeVars>>

\* The deferred releaseWaiter: under s.mu only.
InboxRelease ==
  /\ cpc = "release"
  /\ consumers' = consumers - 1
  /\ cpc' = "none" /\ calls' = calls - 1
  /\ UNCHANGED <<mailVars, wakeVars>>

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
  /\ UNCHANGED <<unsent, unread, announced, handed, inboxVars, spawned, sweeps, ids, reading>>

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
  /\ UNCHANGED <<unsent, unread, announced, woken, inboxVars, spawned, sweeps, ids, reading>>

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
  /\ UNCHANGED <<unsent, unread, announced, handed, inboxVars, spawned, sweeps, ids, reading>>

\* Nothing left to happen in the bounds.
Done ==
  /\ unsent = {} /\ announced = unread
  /\ wpc = "idle" /\ spawned = 0 /\ sweeps = 0
  /\ cpc = "none" /\ calls = 0
  /\ UNCHANGED vars

Next ==
  \/ \E m \in Msgs : SendAppend(m) \/ SendWakeInbox(m)
  \/ InboxRegister \/ InboxFirstRead \/ InboxSecondRead \/ InboxWaitEnds
  \/ InboxCancelled \/ InboxLastRead \/ InboxRelease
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
