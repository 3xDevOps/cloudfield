export const title = "Question answers: one question, its question.answer requests, the deadline sweeper and a replacement";

const states = {
  open: "open",
  answered: "answered",
  answered_late: "answered late",
  defaulted: "defaulted",
  withdrawn: "withdrawn",
  superseded: "superseded",
  dismissed: "dismissed",
};

const request = {
  idle: "not sent",
  close: "read the question, holds authorizationMu",
  deliver: "recorded, delivering as the next prompt",
  reopen: "delivery not sent, reopening",
  done: "answered",
};

const question = (v) => {
  const who = v.ans.by === "none" ? "" : ` by ${v.ans.by}`;
  const kind = v.ans.kind === "" ? "" : `, holds a ${v.ans.kind} answer${who} at version ${v.ans.ver}`;
  return `${v.src === "needs-input" ? "Needs-input" : "Asked"} question ${states[v.st]} at version ${v.ver}${kind}`;
};

const response = (r) => {
  if (r.kind === "") return "";
  if (r.kind === "ok") return `, told ${r.state} version ${r.version}${r.replay ? " (replay)" : ""}`;
  return `, refused ${r.reason}`;
};

export const state = (v) => {
  const out = { Question: question(v) };
  for (const r of Object.keys(v.req).sort()) out[`Request ${r}`] = request[v.req[r].pc] + response(v.resp[r]);
  out.Sweeper = v.swpc === "idle" ? "idle" : `read the question due at version ${v.swver}`;
  return out;
};

const moved = (from, to) => Object.keys(to.req).find((r) => JSON.stringify(from.req[r]) !== JSON.stringify(to.req[r]));

const told = (r, to) => {
  const x = to.resp[r];
  if (x.kind === "ok") return `; ${r} is told ${x.state} at version ${x.version}${x.replay ? " (a replay)" : ""}`;
  if (x.kind === "refused") return `; ${r} is refused: ${x.reason}`;
  return "";
};

const mails = (n) => (n === 1 ? "1 reply mail" : `${n} reply mails`);

const last = (v) => v.log[Object.keys(v.log).length];

export const step = (action, from, to) => {
  const r = moved(from, to);
  switch (action) {
    case "AnsRead": {
      const q = to.req[r];
      const named = q.rv === 0 ? "no version" : `version ${q.rv}`;
      return `${r}: ${q.mem} answers ${q.val} with key ${q.key}, naming ${named}; AnswerQuestion reads the question at version ${q.sv}` + told(r, to);
    }
    case "AnsClose": {
      const grew = Object.keys(to.log).length > Object.keys(from.log).length;
      if (!grew) return `${r}: CloseQuestion changes nothing` + told(r, to);
      const e = last(to);
      return `${r}: CloseQuestion records ${e.by}'s answer as ${states[e.to]} at version ${e.ver} with ${mails(e.mails)}` + told(r, to);
    }
    case "AnsDeliver":
      if (to.req[r].pc === "reopen") return `${r}: run.inject reports the answer not sent`;
      return to.resp[r].kind === "ok" ? `${r}: run.inject delivers the answer` + told(r, to) : `${r}: the delivery is uncertain` + told(r, to);
    case "AnsReopen":
      return `${r}: ReopenQuestion leaves the question ${states[to.st]}` + told(r, to);
    case "SweepRead":
      return `the sweeper's DueQuestions reads the question at version ${to.swver}`;
    case "SweepClose":
      if (Object.keys(to.log).length === Object.keys(from.log).length) return "the sweeper's CloseQuestion changes nothing";
      return `the sweeper's CloseQuestion takes the default at version ${last(to).ver}${last(to).by === "none" ? "" : ` naming ${last(to).by}`} with ${mails(last(to).mails)}`;
    case "Replace":
      return `the asker replaces the question with version ${to.ver}`;
    case "Withdraw":
      return "the asker withdraws the question";
    case "ReportAgain":
      return "the session reports needs-input again";
    case "PromptSupersedes":
      return "a member's prompt reaches the session and supersedes the question";
    case "RunEnds":
      return "the session ends";
    case "Archive":
      return "the session is archived";
    case "Dismiss":
      return "a member dismisses the question";
    case "PlantReplyKey":
    {
      const k = to.mailKeys.find((x) => !from.mailKeys.some((y) => y[1] === x[1] && y[2] === x[2]));
      return `a stored message of the session already holds reply key question:<id>:${k[1]}:${k[2]}`;
    }
    case "Done":
      return null;
  }
  return action;
};
