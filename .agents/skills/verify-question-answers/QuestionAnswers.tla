-------------------------- MODULE QuestionAnswers --------------------------
(* One question a session asked its owner, the question.answer requests
   that answer it, the deadline sweeper, a replacement by the asker, and the
   delivery of a needs-input answer as the session's next prompt. Each
   action names the code it stands for in internal/sshd/question_answer.go,
   internal/coord/questions.go, internal/store/questions.go and
   internal/store/question_versions.go. Every store transaction is one
   action: SQLite runs them one at a time. *)
EXTENDS Naturals, Sequences, FiniteSets

CONSTANTS Reqs,        \* question.answer requests, each answered once
          Members,     \* members who may answer (owner or control holder)
          Keys,        \* idempotency keys a request may carry; "none" is no key
          Vals,        \* the answers a request may give
          MaxVersion,  \* replacements stop at this version
          Sources,     \* the question kinds checked: "ask", "needs-input"
          AuthMu,      \* TRUE: question.answer holds s.authorizationMu (admitRecipient)
          Plant,       \* TRUE: one run_messages row may already hold a reply key
          Broken       \* "none", or the scratch break the run checks (see SKILL.md)

NI == "needs-input"
NoKey == "none"
NoOne == "none"
NoAns == [kind |-> "", by |-> NoOne, val |-> "", ver |-> 0, key |-> NoKey]
NoResp == [kind |-> "", reason |-> "", state |-> "", version |-> 0, replay |-> FALSE, sent |-> FALSE,
           fver |-> 0, fst |-> "", fby |-> NoOne, fkey |-> NoKey]

VARIABLES
  src,         \* questions.source
  st,          \* questions.state
  ver,         \* questions.version
  ans,         \* answer_kind/answered_by/answer/answer_version/answer_key
  live,        \* the asking run is not in a terminal status
  parentLive,  \* the run is a live parent's attached subsession
  archived,    \* the run was archived
  newerNI,     \* the run filed a newer needs-input question
  mailKeys,    \* run_messages idempotency keys from the run: <<version, state>> of replyKey
  planted,     \* the Plant row was written
  log,         \* every state change that recorded or cleared an answer, in order
  lock,        \* the request holding s.authorizationMu, or "none"
  req,         \* each request's progress
  swpc,        \* the sweeper: "idle" or "close"
  swver,       \* the version DueQuestions read
  resp         \* each request's response

qVars == <<src, st, ver, ans, live, parentLive, archived, newerNI>>
vars == <<qVars, mailKeys, planted, log, lock, req, swpc, swver, resp>>

Init ==
  /\ src \in Sources /\ st = "open" /\ ver = 1 /\ ans = NoAns
  /\ live = TRUE /\ parentLive \in BOOLEAN /\ archived = FALSE /\ newerNI = FALSE
  /\ mailKeys = {} /\ planted = FALSE /\ log = <<>> /\ lock = "none"
  /\ req = [r \in Reqs |-> [pc |-> "idle", mem |-> NoOne, key |-> NoKey, val |-> "", rv |-> 0, eff |-> 0,
                            sv |-> 0, to |-> "", mail |-> FALSE, rstate |-> "", rver |-> 0]]
  /\ swpc = "idle" /\ swver = 0
  /\ resp = [r \in Reqs |-> NoResp]

LockFree == ~AuthMu \/ lock = "none"
Take(r) == IF AuthMu THEN r ELSE "none"

Refuse(r, reason, fver, fst, fa) ==
  resp' = [resp EXCEPT ![r] = [NoResp EXCEPT !.kind = "refused", !.reason = reason,
                               !.fver = fver, !.fst = fst, !.fby = fa.by, !.fkey = fa.key]]

Ok(r, state, version, replay, sent) ==
  resp' = [resp EXCEPT ![r] = [NoResp EXCEPT !.kind = "ok", !.state = state, !.version = version,
                               !.replay = replay, !.sent = sent]]

---------------------------------------------------------------------------
(* question.answer *)

\* sshd questionAnswer -> admitRecipient takes s.authorizationMu -> coord
\* AnswerQuestion: s.Question reads the question (QuestionByID, no
\* transaction), picks the version (0 means 1, refused past version 1),
\* computes settled, refuses a stale version, and sizes the reply mail
\* unless settled or needs-input. A refusal returns and releases the lock.
AnsRead(r) ==
  /\ req[r].pc = "idle" /\ LockFree
  /\ \E m \in Members, k \in Keys, x \in Vals, rv \in 0..ver :
       LET eff     == IF rv = 0 THEN 1 ELSE rv
           settled == (k # NoKey /\ k = ans.key) \/ st \notin {"open", "defaulted"}
           to      == IF st = "defaulted" THEN "answered_late" ELSE "answered"
           next    == [req[r] EXCEPT !.mem = m, !.key = k, !.val = x, !.rv = rv, !.eff = eff, !.sv = ver,
                                     !.to = to, !.mail = ~settled /\ src # NI]
       IN CASE rv = 0 /\ ver > 1 ->
                 /\ req' = [req EXCEPT ![r] = [next EXCEPT !.pc = "done"]]
                 /\ Refuse(r, "version_required", ver, st, ans)
                 /\ UNCHANGED lock
            [] ~settled /\ eff # ver ->
                 /\ req' = [req EXCEPT ![r] = [next EXCEPT !.pc = "done"]]
                 /\ Refuse(r, "version_changed", ver, st, ans)
                 /\ UNCHANGED lock
            [] OTHER ->
                 /\ req' = [req EXCEPT ![r] = [next EXCEPT !.pc = "close"]]
                 /\ lock' = Take(r)
                 /\ UNCHANGED resp
  /\ UNCHANGED <<qVars, mailKeys, planted, log, swpc, swver>>

\* store CloseQuestion, one transaction: the UPDATE guarded by version and
\* state, then questionReply -> insertQuestionReply. A lost UPDATE is sorted
\* into replayed, key conflict, changed or closed; sshd turns that into the
\* response (questionAnswer's replay branch, questionChangeError,
\* questionClosed). admitRecipient releases the lock as it returns.
AnsClose(r) ==
  /\ req[r].pc = "close"
  /\ LET q       == req[r]
         fromOk  == IF q.to = "answered" THEN st = "open" ELSE st = "defaulted" /\ live
         stateOk == fromOk \/ (Broken = "noStateGuard" /\ q.to = "answered")
         verOk   == ver = q.eff \/ Broken = "noVersionGuard"
         win     == stateOk /\ verOk
         target  == IF ~q.mail THEN (IF live THEN "nomail" ELSE "noreader")
                    ELSE IF live THEN "run"
                    ELSE IF q.to = "answered" /\ parentLive THEN "parent" ELSE "noreader"
         mkey    == <<q.sv, q.to>>
         taken   == mkey \in mailKeys
         n       == IF target \in {"run", "parent"} /\ ~taken THEN 1 ELSE 0
         replay  == q.key # NoKey /\ ans.key = q.key /\ ans.val = q.val /\ ans.by = q.mem /\ ans.ver = q.eff
         keyConf == q.key # NoKey /\ ans.key = q.key
         changed == ver # q.eff /\ (st = "open" \/ (st = "defaulted" /\ q.to = "answered_late"))
     IN
     CASE win /\ target = "noreader" ->
            /\ req' = [req EXCEPT ![r].pc = "done"]
            /\ Refuse(r, "no_reader", ver, st, ans)
            /\ UNCHANGED <<qVars, mailKeys, log>>
       [] win /\ target \in {"run", "parent"} /\ taken /\ Broken # "silentMailConflict" ->
            /\ req' = [req EXCEPT ![r].pc = "done"]
            /\ Refuse(r, "mail_key_taken", ver, st, ans)
            /\ UNCHANGED <<qVars, mailKeys, log>>
       [] win ->
            /\ st' = q.to
            /\ ans' = [kind |-> "person", by |-> q.mem, val |-> q.val, ver |-> ver, key |-> q.key]
            /\ mailKeys' = IF n = 1 THEN mailKeys \cup {mkey} ELSE mailKeys
            /\ log' = Append(log, [ev |-> "answer", by |-> q.mem, to |-> q.to, ver |-> ver, eff |-> q.eff,
                                   key |-> q.key, mails |-> n, req |-> r])
            /\ IF src = NI
                 THEN /\ req' = [req EXCEPT ![r].pc = "deliver", ![r].rstate = q.to, ![r].rver = ver]
                      /\ UNCHANGED resp
                 ELSE /\ req' = [req EXCEPT ![r].pc = "done"]
                      /\ Ok(r, q.to, ver, FALSE, FALSE)
            /\ UNCHANGED <<src, ver, live, parentLive, archived, newerNI>>
       [] replay ->
            /\ req' = [req EXCEPT ![r].pc = "done"]
            /\ IF src = NI /\ Broken # "replayNeedsInput"
                 THEN Refuse(r, "already_answered", ver, st, ans)
                 ELSE Ok(r, st, ans.ver, TRUE, FALSE)
            /\ UNCHANGED <<qVars, mailKeys, log>>
       [] keyConf ->
            /\ req' = [req EXCEPT ![r].pc = "done"]
            /\ Refuse(r, "key_conflict", ver, st, ans)
            /\ UNCHANGED <<qVars, mailKeys, log>>
       [] changed ->
            /\ req' = [req EXCEPT ![r].pc = "done"]
            /\ Refuse(r, "version_changed", ver, st, ans)
            /\ UNCHANGED <<qVars, mailKeys, log>>
       [] OTHER ->
            /\ req' = [req EXCEPT ![r].pc = "done"]
            /\ Refuse(r, IF st \in {"answered", "answered_late"} \/ Broken = "reasonOnEveryClose"
                         THEN "already_answered" ELSE "closed", ver, st, ans)
            /\ UNCHANGED <<qVars, mailKeys, log>>
  /\ lock' = "none"
  /\ UNCHANGED <<planted, swpc, swver>>

\* sshd deliverNeedsInputAnswer, after the lock is released: run.inject
\* posts the answer. Sent: the answer is told. Uncertain receipt or an
\* internal error: it stays answered (undo false). Not sent, or any other
\* error: undo, and AnsReopen runs.
AnsDeliver(r) ==
  /\ req[r].pc = "deliver"
  /\ \E o \in {"sent", "uncertain", "internal", "notsent"} :
       CASE o = "sent" ->
              /\ req' = [req EXCEPT ![r].pc = "done"]
              /\ Ok(r, req[r].rstate, req[r].rver, FALSE, TRUE)
         [] o \in {"uncertain", "internal"} ->
              /\ req' = [req EXCEPT ![r].pc = "done"]
              /\ Refuse(r, "uncertain", ver, st, ans)
         [] OTHER ->
              /\ req' = [req EXCEPT ![r].pc = "reopen"]
              /\ UNCHANGED resp
  /\ UNCHANGED <<qVars, mailKeys, planted, log, lock, swpc, swver>>

\* coord ReopenQuestion -> store ReopenQuestion, one UPDATE: only an
\* answered question this member answered; superseded once a newer
\* needs-input question exists, dismissed once archived, else open.
AnsReopen(r) ==
  /\ req[r].pc = "reopen"
  /\ IF st = "answered" /\ ans.by = req[r].mem
       THEN /\ st' = CASE newerNI -> "superseded" [] archived -> "dismissed" [] OTHER -> "open"
            /\ ans' = NoAns
            /\ log' = Append(log, [ev |-> "reopen", by |-> req[r].mem, to |-> "", ver |-> ver, eff |-> 0,
                                   key |-> NoKey, mails |-> 0, req |-> r])
       ELSE UNCHANGED <<st, ans, log>>
  /\ req' = [req EXCEPT ![r].pc = "done"]
  /\ Refuse(r, "not_delivered", ver, st, ans)
  /\ UNCHANGED <<src, ver, live, parentLive, archived, newerNI, mailKeys, planted, lock, swpc, swver>>

---------------------------------------------------------------------------
(* The deadline sweeper: coord defaultDueQuestions *)

\* store DueQuestions: open, deadline passed, run live. Only a question from
\* ask or a report has a default; the deadline is taken as passed.
SweepRead ==
  /\ swpc = "idle" /\ src # NI /\ st = "open" /\ live
  /\ swpc' = "close" /\ swver' = ver
  /\ UNCHANGED <<qVars, mailKeys, planted, log, lock, req, resp>>

\* store CloseQuestion to defaulted, Kind default, Version the read one,
\* Reply keyed replyKey(q, defaulted). A lost change is skipped; a failed
\* transaction ends the pass.
SweepClose ==
  /\ swpc = "close"
  /\ LET win   == ver = swver /\ st = "open" /\ live
         mkey  == <<swver, "defaulted">>
         taken == mkey \in mailKeys
         by    == IF Broken = "sweeperNamesMember" THEN CHOOSE m \in Members : TRUE ELSE NoOne
     IN IF win /\ ~(taken /\ Broken # "silentMailConflict")
          THEN /\ st' = "defaulted"
               /\ ans' = [kind |-> "default", by |-> by, val |-> "default", ver |-> ver, key |-> NoKey]
               /\ mailKeys' = mailKeys \cup {mkey}
               /\ log' = Append(log, [ev |-> "default", by |-> by, to |-> "defaulted", ver |-> ver, eff |-> swver,
                                      key |-> NoKey, mails |-> IF taken THEN 0 ELSE 1, req |-> "sweeper"])
          ELSE UNCHANGED <<st, ans, mailKeys, log>>
  /\ swpc' = "idle"
  /\ UNCHANGED <<src, ver, live, parentLive, archived, newerNI, planted, lock, req, swver, resp>>

---------------------------------------------------------------------------
(* Everything else that changes the question *)

\* store ReplaceQuestion (coord askOwner with replaces), one transaction:
\* an open question from ask moves to the next version.
Replace ==
  /\ src # NI /\ st = "open" /\ ver < MaxVersion
  /\ ver' = ver + 1
  /\ UNCHANGED <<src, st, ans, live, parentLive, archived, newerNI, mailKeys, planted, log, lock, req, swpc, swver, resp>>

\* store WithdrawQuestion: the session withdraws its open question.
Withdraw ==
  /\ src # NI /\ st = "open"
  /\ st' = "withdrawn"
  /\ UNCHANGED <<src, ver, ans, live, parentLive, archived, newerNI, mailKeys, planted, log, lock, req, swpc, swver, resp>>

\* coord reportQuestionsDone -> SupersedeNeedsInputQuestions: the run reports
\* needs-input again, filing a newer question and superseding this one if open.
ReportAgain ==
  /\ src = NI /\ ~newerNI
  /\ newerNI' = TRUE
  /\ st' = IF st = "open" THEN "superseded" ELSE st
  /\ UNCHANGED <<src, ver, ans, live, parentLive, archived, mailKeys, planted, log, lock, req, swpc, swver, resp>>

\* sshd runInject -> promptAnswersInput -> SupersedeNeedsInputPostedBy: a
\* member's own prompt reached the session.
PromptSupersedes ==
  /\ src = NI /\ st = "open"
  /\ st' = "superseded"
  /\ UNCHANGED <<src, ver, ans, live, parentLive, archived, newerNI, mailKeys, planted, log, lock, req, swpc, swver, resp>>

RunEnds ==
  /\ live
  /\ live' = FALSE
  /\ UNCHANGED <<src, st, ver, ans, parentLive, archived, newerNI, mailKeys, planted, log, lock, req, swpc, swver, resp>>

\* Archiving an ended run runs dismissQuestions on its open questions.
Archive ==
  /\ ~live /\ ~archived
  /\ archived' = TRUE
  /\ st' = IF st = "open" THEN "dismissed" ELSE st
  /\ UNCHANGED <<src, ver, ans, live, parentLive, newerNI, mailKeys, planted, log, lock, req, swpc, swver, resp>>

\* sshd questionDismiss -> admitRecipient -> store DismissQuestion.
Dismiss ==
  /\ ~live /\ st = "open" /\ LockFree
  /\ st' = "dismissed"
  /\ UNCHANGED <<src, ver, ans, live, parentLive, archived, newerNI, mailKeys, planted, log, lock, req, swpc, swver, resp>>

\* A run_messages row from the run already holds a reply key, as
\* TestReplyKeyTakenBySessionMailLosesNoAnswer plants one with
\* AppendRunMessage; coord refuses "question:" keys from send, ask and reply.
PlantReplyKey ==
  /\ Plant /\ ~planted /\ src # NI
  /\ \E v \in 1..MaxVersion, t \in {"answered", "answered_late", "defaulted"} :
       mailKeys' = mailKeys \cup {<<v, t>>}
  /\ planted' = TRUE
  /\ UNCHANGED <<qVars, log, lock, req, swpc, swver, resp>>

Done ==
  /\ \A r \in Reqs : req[r].pc = "done"
  /\ swpc = "idle"
  /\ UNCHANGED vars

Next ==
  \/ \E r \in Reqs : AnsRead(r) \/ AnsClose(r) \/ AnsDeliver(r) \/ AnsReopen(r)
  \/ SweepRead \/ SweepClose
  \/ Replace \/ Withdraw \/ ReportAgain \/ PromptSupersedes
  \/ RunEnds \/ Archive \/ Dismiss \/ PlantReplyKey
  \/ Done

Spec == Init /\ [][Next]_vars

---------------------------------------------------------------------------
(* The rules *)

Recorded(i) == log[i].ev \in {"answer", "default"}

\* 1. The recorded answer's version is the version the answering request
\* named (1 for none), and a default's the version the sweeper read.
VersionIsTheOneNamed ==
  \A i \in 1..Len(log) : Recorded(i) => log[i].ver = log[i].eff

\* 2. At most one person's answer is recorded between reopenings: a second
\* answerer never overwrites one.
OneAnswerBetweenReopenings ==
  \A i, j \in 1..Len(log) :
    (i < j /\ log[i].ev = "answer" /\ log[j].ev = "answer")
      => \E k \in (i + 1)..(j - 1) : log[k].ev = "reopen"

\* 3. A default names no person, and a person's answer is never a default.
DefaultNamesNoPerson ==
  /\ \A i \in 1..Len(log) :
       /\ log[i].ev = "default" => log[i].by = NoOne
       /\ log[i].ev = "answer" => log[i].by # NoOne /\ log[i].to # "defaulted"
  /\ st = "defaulted" => ans.by = NoOne

\* 4. Every recorded answer or default of a non-needs-input question wrote
\* exactly one reply mail in its transaction; a needs-input answer none.
OneMailPerRecord ==
  \A i \in 1..Len(log) : Recorded(i) => log[i].mails = IF src = NI THEN 0 ELSE 1

\* 5a. Requests with the same key and answer that succeed report the same
\* state and version, and a key records at most one answer between
\* reopenings.
RetryReturnsTheFirstResult ==
  /\ \A r1, r2 \in Reqs :
       (/\ resp[r1].kind = "ok" /\ resp[r2].kind = "ok"
        /\ req[r1].key # NoKey /\ req[r1].key = req[r2].key /\ req[r1].val = req[r2].val)
         => resp[r1].state = resp[r2].state /\ resp[r1].version = resp[r2].version
  /\ \A i, j \in 1..Len(log) :
       (i < j /\ log[i].ev = "answer" /\ log[j].ev = "answer" /\ log[i].key # NoKey /\ log[i].key = log[j].key)
         => \E k \in (i + 1)..(j - 1) : log[k].ev = "reopen"

\* 5b. A needs-input answer is reported as taken only by the request whose
\* own run.inject delivery was sent, never by a replay.
NeedsInputOkOnlyWhenSent ==
  src = NI => \A r \in Reqs : resp[r].kind = "ok" => resp[r].sent

\* 6. version_changed is given only when the version named differs from the
\* question's, and already_answered only while a person's answer under
\* another key is recorded (or, on purpose, to a needs-input retry of the
\* answer itself).
RefusalReasonsAreTrue ==
  \A r \in Reqs :
    /\ resp[r].reason = "version_changed" => resp[r].fver # req[r].eff
    /\ resp[r].reason = "already_answered" =>
         /\ resp[r].fst \in {"answered", "answered_late"}
         /\ resp[r].fby # NoOne
         /\ (resp[r].fkey # req[r].key \/ req[r].key = NoKey \/ src = NI)

=============================================================================
