---------------------------- MODULE MailWake ----------------------------
(* The wake the server owes one session for its unread mail. Each action
   names the code it stands for in internal/coord/mailbox.go,
   internal/coord/acp_wake.go, internal/coord/socket.go and
   internal/store/coord.go. *)
EXTENDS Naturals, FiniteSets

CONSTANTS N,       \* messages other sessions send the run, numbered in send order
          Calls,   \* inbox --wait calls the run's agent makes, one at a time
          Sweeps,  \* wakeEnhanced calls not started by new mail: sweepEnhancedWakes, WakeIdle
          Turns,   \* agent turns no wake starts: a person's prompt, a task notification
          Kinds,   \* the sessions checked: "enhanced", "codex"
          Refusals \* whether the model provider can refuse an Enhanced session's turns

Msgs == 1..N

VARIABLES
  kind,       \* "enhanced": an Enhanced session; "codex": a Standard Codex session on its app-server
  unsent,     \* messages not yet appended
  unread,     \* appended, unacknowledged: what ListUnackedRunMessageIDs lists
  announced,  \* appended messages whose wakeInbox ran
  prompted,   \* messages a wake prompt was handed for (a refused prompt included)
  woken,      \* s.enhancedWoken[run]
  batch,      \* the outstanding batch: unread messages stamped with a delivery_token
  tokenHeld,  \* the agent holds that batch's ack token from a call that returned it
  turn,       \* the agent turn in flight, 0 for none (AgentTurn)
  turnNo,     \* the latest turn's number
  normal,     \* turns that ended with end_turn (AgentTurnStop)
  starts,     \* turns left that no wake starts
  readIds,    \* s.enhancedReads[run]: the batch the latest read returned, {} for none
  readTurn,   \* the turn in flight when that read began, 0 for none
  readWr,     \* its written flag: readWritten found the same turn in flight
  consumers,  \* s.inboxConsumers[run]
  cpc,        \* where the agent's Service.Inbox call is
  cbegun,     \* the turn in flight when the call began (turnBegun)
  pending,    \* the messages its latest DeliverRunMessages returned
  calls,      \* inbox calls left
  spawned,    \* wake goroutines wakeEnhancedLocked started that have not run
  sweeps,     \* sweep or WakeIdle calls of wakeEnhanced left
  wpc,        \* where the wakeEnhanced holding enhancedWakeLock is
  ids,        \* the unread IDs it listed
  reading,    \* what its admission callback read of s.inboxConsumers[run] > 0
  refusing,   \* the scheduler's refusedTurns > 0
  clearing,   \* endRefusals reset the count; its MailOwedAgain has not run
  turnMail,   \* messages the turn in flight was prompted for
  refusedMail, \* messages whose latest prompt's turn the provider refused, since the count last reset
  owedAgain,  \* those messages once the count reset, until prompted for again
  cleared     \* s.enhancedClears[run] moved since the wake's callback read it

mailVars  == <<kind, unsent, unread, announced, prompted, woken, batch, tokenHeld>>
turnVars  == <<turn, turnNo, normal, starts>>
readVars  == <<readIds, readTurn, readWr>>
inboxVars == <<consumers, cpc, cbegun, pending, calls>>
wakeVars  == <<spawned, sweeps, wpc, ids, reading>>
refusalVars == <<refusing, clearing, turnMail, refusedMail, owedAgain, cleared>>
vars == <<mailVars, turnVars, readVars, inboxVars, wakeVars, refusalVars>>

Init ==
  /\ kind \in Kinds
  /\ unsent = Msgs /\ unread = {} /\ announced = {} /\ prompted = {} /\ woken = {}
  /\ batch = {} /\ tokenHeld = FALSE
  /\ turn = 0 /\ turnNo = 0 /\ normal = {} /\ starts = Turns
  /\ readIds = {} /\ readTurn = 0 /\ readWr = FALSE
  /\ consumers = 0 /\ cpc = "none" /\ cbegun = 0 /\ pending = {} /\ calls = Calls
  /\ spawned = 0 /\ sweeps = Sweeps /\ wpc = "idle" /\ ids = {} /\ reading = FALSE
  /\ refusing = FALSE /\ clearing = FALSE /\ turnMail = {} /\ refusedMail = {} /\ owedAgain = {} /\ cleared = FALSE

\* Scheduler.Wakeable: an idle Enhanced session; a Codex session on its
\* app-server takes a prompt mid-turn as a steer.
Wakeable == kind = "codex" \/ turn = 0

\* Scheduler.AgentTurn: only an Enhanced session has an agent session whose
\* turn it reports.
TurnNow == IF kind = "enhanced" THEN turn ELSE 0

\* Service.readInTurn: the latest read was written in the turn it began in,
\* and that turn ended with end_turn.
ReadInTurn == IF readIds # {} /\ readWr /\ readTurn \in normal THEN readIds ELSE {}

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
  /\ UNCHANGED <<kind, announced, prompted, woken, batch, tokenHeld, turnVars, readVars, inboxVars, wakeVars, refusalVars>>

\* wakeInbox under s.mu: offerWakeLocked -> wakeEnhancedLocked starts a
\* wake goroutine unless an inbox call is consuming. The waiter channel it
\* closes only ends a sleep that InboxWaitEnds can end anyway.
SendWakeInbox(m) ==
  /\ m \in (Msgs \ unsent) \ announced
  /\ announced' = announced \cup {m}
  /\ spawned' = IF consumers > 0 THEN spawned ELSE spawned + 1
  /\ UNCHANGED <<kind, unsent, unread, prompted, woken, batch, tokenHeld, turnVars, readVars, inboxVars, sweeps, wpc, ids, reading, refusalVars>>

---------------------------------------------------------------------------
(* The agent's turns, as the agent session reports them. *)

TurnStarts ==
  /\ turn = 0 /\ starts > 0
  /\ turnNo' = turnNo + 1 /\ turn' = turnNo + 1 /\ starts' = starts - 1
  /\ UNCHANGED <<normal, mailVars, readVars, inboxVars, wakeVars, refusalVars>>

\* The turn ends with end_turn, or is cancelled, fails or stops on a limit,
\* or the provider refuses it (acpDriver.turnEnded counts it).
TurnEnds ==
  /\ turn # 0
  /\ \/ normal' = normal \cup {turn} /\ UNCHANGED <<refusing, refusedMail>>
     \/ normal' = normal /\ UNCHANGED <<refusing, refusedMail>>
     \/ /\ Refusals /\ kind = "enhanced"
        /\ normal' = normal /\ refusing' = TRUE
        /\ refusedMail' = refusedMail \cup turnMail
  /\ turn' = 0 /\ turnMail' = {}
  /\ UNCHANGED <<turnNo, starts, mailVars, readVars, inboxVars, wakeVars, clearing, owedAgain, cleared>>

---------------------------------------------------------------------------
(* The end of the refusals: scheduler/refused_turns.go endRefusals. That
   mail starts no turn at refusedTurnsStop needs no action: WakeRefused and
   WakePromptFails already let any wake come to nothing. *)

\* A turn ended another way, or the conversation, model, login or mode
\* changed: the count goes to zero under Scheduler.mu.
RefusalsEnd ==
  /\ refusing /\ ~clearing
  /\ refusing' = FALSE /\ clearing' = TRUE
  /\ owedAgain' = owedAgain \cup refusedMail /\ refusedMail' = {}
  /\ UNCHANGED <<mailVars, turnVars, readVars, inboxVars, wakeVars, turnMail, cleared>>

\* Service.MailOwedAgain, under Service.mu only, not enhancedWakeLock: it can
\* run between a wake's prompt and its mark, which the count it moves stops.
MailOwedAgain ==
  /\ clearing /\ clearing' = FALSE
  /\ woken' = {} /\ cleared' = TRUE
  /\ UNCHANGED <<kind, unsent, unread, announced, prompted, batch, tokenHeld, turnVars, readVars, inboxVars, wakeVars, refusing, turnMail, refusedMail, owedAgain>>

---------------------------------------------------------------------------
(* The agent's inbox --wait: Service.Inbox with WaitSeconds > 0, run in a
   turn or left running outside one. *)

\* turnBegun, before enterRun and waiter.
InboxBegins ==
  /\ cpc = "none" /\ calls > 0
  /\ cbegun' = TurnNow /\ cpc' = "begun"
  /\ UNCHANGED <<mailVars, turnVars, readVars, consumers, pending, calls, wakeVars, refusalVars>>

\* Service.waiter: under inboxAdmissionLock, then s.mu.
InboxRegister ==
  /\ cpc = "begun" /\ ~admissionHeld
  /\ consumers' = consumers + 1
  /\ cpc' = "read1"
  /\ UNCHANGED <<mailVars, turnVars, readVars, cbegun, pending, calls, wakeVars, refusalVars>>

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
  /\ UNCHANGED <<kind, unsent, announced, prompted, woken, turnVars, readVars, consumers, cbegun, calls, wakeVars, refusalVars>>

InboxSecondRead ==
  /\ cpc = "read2"
  /\ Deliver(unread, batch, "sleep")
  /\ UNCHANGED <<kind, unsent, unread, announced, prompted, woken, tokenHeld, turnVars, readVars, consumers, cbegun, calls, wakeVars, refusalVars>>

\* The select ends on the waiter channel or the timer.
InboxWaitEnds ==
  /\ cpc = "sleep" /\ cpc' = "read3"
  /\ UNCHANGED <<mailVars, turnVars, readVars, consumers, cbegun, pending, calls, wakeVars, refusalVars>>

\* The select ends on ctx.Done: the caller went away; no last read.
InboxCancelled ==
  /\ cpc = "sleep" /\ cpc' = "returning"
  /\ UNCHANGED <<mailVars, turnVars, readVars, consumers, cbegun, pending, calls, wakeVars, refusalVars>>

\* The read after the wait returns what it finds, empty or not.
InboxLastRead ==
  /\ cpc = "read3"
  /\ Deliver(unread, batch, "returning")
  /\ UNCHANGED <<kind, unsent, unread, announced, prompted, woken, tokenHeld, turnVars, readVars, consumers, cbegun, calls, wakeVars, refusalVars>>

\* After its last read Inbox looks up report bodies (GetCoordReport) and
\* counts the rest (CountUndeliveredRunMessages); noteRead then records the
\* batch with the turn the call began in, or forgets the last read when the
\* batch is empty.
InboxReturns ==
  /\ cpc = "returning" /\ cpc' = "released-ok"
  /\ readIds' = pending /\ readTurn' = cbegun /\ readWr' = FALSE
  /\ UNCHANGED <<mailVars, turnVars, consumers, cbegun, pending, calls, wakeVars, refusalVars>>

\* GetCoordReport or CountUndeliveredRunMessages fails, or ctx is done:
\* an error and no messages, and no noteRead.
InboxFails ==
  /\ cpc = "returning" /\ cpc' = "released-error"
  /\ UNCHANGED <<mailVars, turnVars, readVars, consumers, cbegun, pending, calls, wakeVars, refusalVars>>

\* The deferred releaseWaiter (under s.mu only). On success the batch and
\* its ack token go back to the agent.
InboxRelease ==
  /\ cpc \in {"released-ok", "released-error"}
  /\ consumers' = consumers - 1
  /\ tokenHeld' = IF cpc = "released-ok" /\ pending # {} THEN TRUE ELSE tokenHeld
  /\ cpc' = IF cpc = "released-ok" /\ pending # {} THEN "responding" ELSE "none"
  /\ calls' = calls - 1
  /\ UNCHANGED <<kind, unsent, unread, announced, prompted, woken, batch, turnVars, readVars, cbegun, pending, wakeVars, refusalVars>>

\* socket.go writes the response, then readWritten: the read counts as
\* written when the turn it began in is still the one in flight (two "no
\* turn" values are equal), and is forgotten otherwise.
InboxResponds ==
  /\ cpc = "responding"
  /\ IF TurnNow = readTurn
       THEN readWr' = TRUE /\ readIds' = readIds
       ELSE readWr' = FALSE /\ readIds' = {}
  /\ cpc' = "none" /\ pending' = {}
  /\ UNCHANGED <<mailVars, turnVars, readTurn, consumers, cbegun, calls, wakeVars, refusalVars>>

\* The response write fails: no readWritten.
InboxResponseLost ==
  /\ cpc = "responding"
  /\ cpc' = "none" /\ pending' = {}
  /\ UNCHANGED <<mailVars, turnVars, readVars, consumers, cbegun, calls, wakeVars, refusalVars>>

---------------------------------------------------------------------------
(* Service.wakeEnhanced with typed false, under enhancedWakeLock. *)

\* Waker.Wakeable is false: return.
StartWake ==
  /\ wpc' = IF Wakeable THEN "list" ELSE "idle"

WakeStartSpawned ==
  /\ wpc = "idle" /\ spawned > 0
  /\ spawned' = spawned - 1 /\ StartWake
  /\ UNCHANGED <<mailVars, turnVars, readVars, inboxVars, sweeps, ids, reading, refusalVars>>

WakeStartSweep ==
  /\ wpc = "idle" /\ sweeps > 0
  /\ sweeps' = sweeps - 1 /\ StartWake
  /\ UNCHANGED <<mailVars, turnVars, readVars, inboxVars, spawned, ids, reading, refusalVars>>

\* ListUnackedRunMessageIDs: one store call.
WakeList ==
  /\ wpc = "list" /\ ids' = unread /\ wpc' = "unwoken"
  /\ UNCHANGED <<mailVars, turnVars, readVars, inboxVars, spawned, sweeps, reading, refusalVars>>

\* readInTurn, then unwoken under s.mu: fresh when a listed ID is neither
\* woken nor read in a turn; woken keeps only the listed IDs.
WakeUnwoken ==
  /\ wpc = "unwoken"
  /\ woken' = woken \cap ids
  /\ wpc' = IF ids \ (woken \cup ReadInTurn) # {} THEN "admit" ELSE "idle"
  /\ UNCHANGED <<kind, unsent, unread, announced, prompted, batch, tokenHeld, turnVars, readVars, inboxVars, spawned, sweeps, ids, reading, refusalVars>>

\* WakeAdmission refuses: return without marking.
WakeRefused ==
  /\ wpc = "admit" /\ wpc' = "idle"
  /\ UNCHANGED <<mailVars, turnVars, readVars, inboxVars, spawned, sweeps, ids, reading, refusalVars>>

\* WakeAdmission runs the callback: it takes inboxAdmissionLock and reads
\* s.inboxConsumers[run] > 0 and s.enhancedClears[run] under s.mu.
WakeAdmitted ==
  /\ wpc = "admit"
  /\ reading' = (consumers > 0)
  /\ wpc' = "prompt"
  /\ cleared' = FALSE
  /\ UNCHANGED <<mailVars, turnVars, readVars, inboxVars, spawned, sweeps, ids, refusing, clearing, turnMail, refusedMail, owedAgain>>

\* With an inbox call consuming, the callback writes no mail prompt and
\* returns nil, and the wake returns without marking. Otherwise
\* Waker.Wake hands the prompt to a session still wakeable, which starts a
\* turn unless one is in flight (a steer); a refusal
\* (domain.ErrPromptRefused) counts as handed. inboxAdmissionLock is
\* released.
WakePrompt ==
  /\ wpc = "prompt"
  /\ reading \/ Wakeable
  /\ prompted' = IF reading THEN prompted ELSE prompted \cup ids
  /\ IF ~reading /\ turn = 0
       THEN turnNo' = turnNo + 1 /\ turn' = turnNo + 1
       ELSE UNCHANGED <<turnNo, turn>>
  /\ wpc' = IF reading THEN "idle" ELSE "mark"
  /\ IF reading \/ ~Refusals
       THEN UNCHANGED <<turnMail, refusedMail, owedAgain>>
       ELSE /\ turnMail' = turnMail \cup ids
            /\ refusedMail' = refusedMail \ ids /\ owedAgain' = owedAgain \ ids
  /\ UNCHANGED <<kind, unsent, unread, announced, woken, batch, tokenHeld, normal, starts, readVars, inboxVars, spawned, sweeps, ids, reading, refusing, clearing, cleared>>

\* Waker.Wake fails another way, or the session is no longer wakeable:
\* return without marking.
WakePromptFails ==
  /\ wpc = "prompt" /\ ~reading
  /\ wpc' = "idle"
  /\ UNCHANGED <<mailVars, turnVars, readVars, inboxVars, spawned, sweeps, ids, reading, refusalVars>>

\* markWokenLocked under s.mu, after a callback that saw no inbox call, and
\* only while s.enhancedClears[run] is what that callback read.
WakeMark ==
  /\ wpc = "mark"
  /\ woken' = IF cleared THEN woken ELSE woken \cup ids
  /\ wpc' = "idle"
  /\ UNCHANGED <<kind, unsent, unread, announced, prompted, batch, tokenHeld, turnVars, readVars, inboxVars, spawned, sweeps, ids, reading, refusalVars>>

\* Nothing left to happen in the bounds.
Done ==
  /\ unsent = {} /\ announced = Msgs
  /\ wpc = "idle" /\ spawned = 0 /\ sweeps = 0
  /\ cpc = "none" /\ calls = 0 /\ turn = 0 /\ starts = 0 /\ ~clearing
  /\ UNCHANGED vars

Next ==
  \/ SendAppend \/ \E m \in Msgs : SendWakeInbox(m)
  \/ TurnStarts \/ TurnEnds \/ RefusalsEnd \/ MailOwedAgain
  \/ InboxBegins \/ InboxRegister \/ InboxFirstRead \/ InboxSecondRead
  \/ InboxWaitEnds \/ InboxCancelled \/ InboxLastRead \/ InboxReturns
  \/ InboxFails \/ InboxRelease \/ InboxResponds \/ InboxResponseLost
  \/ WakeStartSpawned \/ WakeStartSweep \/ WakeList \/ WakeUnwoken
  \/ WakeRefused \/ WakeAdmitted \/ WakePrompt \/ WakePromptFails \/ WakeMark
  \/ Done

Spec == Init /\ [][Next]_vars

---------------------------------------------------------------------------

\* docs/coordination.md: "A session owes a wake while it has unread mail
\* that no wake has yet started a turn for", and a coord.inbox read settles
\* it only when it "began and was answered during one turn" that "ends with
\* end_turn". The code settles a message by marking it woken. Once no inbox
\* call is in flight and no turn is, every unread message marked woken was
\* handed in a wake prompt or read in a turn that ended normally.
WokenMailWasHanded ==
  (cpc = "none" /\ turn = 0) => (woken \cap unread) \subseteq (prompted \cup ReadInTurn)

\* docs/enhanced-sessions.md#a-conversation-the-provider-keeps-refusing
\* and MailOwedAgain in internal/coord/acp_wake.go.
\* Once the refusals ended and no inbox call, turn or
\* wake is in flight, no unread message whose latest prompt's turn was
\* refused before that end is still marked woken, unless read in a turn.
RefusedMailIsOwedAgain ==
  (cpc = "none" /\ turn = 0 /\ wpc = "idle" /\ ~clearing)
    => (woken \cap unread \cap owedAgain) \subseteq ReadInTurn

\* acp_wake.go: "An agent waiting in cloudfield-internal inbox takes the mail
\* from that call; the admission lock orders this against the wait's
\* start". When a wake is about to write a mail prompt, no inbox --wait call
\* of the session is registered.
PromptNeverRacesInboxWait ==
  (wpc = "prompt" /\ ~reading) => consumers = 0

=============================================================================
