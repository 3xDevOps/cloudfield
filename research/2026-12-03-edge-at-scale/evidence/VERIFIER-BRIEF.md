# Brief for a verifier of one evidence file

You did not write the file you are given. Read `COLLECTOR-RULES.md` in
this directory first and obey it.

Check the file's claims against their sources:

1. Every `file:line` citation of this repository: open the lines and
   confirm they say what the sentence claims. Fix wrong line numbers in
   place; correct or strike wrong claims.
2. Every external claim that a verdict rests on (a price, a limit, a
   published share, a quote, a licence, a statement of how another
   product works): fetch the URL again yourself and confirm the number or
   quote is there. For a claim about another project's source code, read
   that source (shallow-clone into a new empty directory under `/tmp`,
   read only, do not run it). If the page does not fetch or does not say
   it, change the claim to "not established" and say why. Check at least
   every number that appears in a comparison table or a worked price, and
   redo each worked sum.
3. Judgement: is each verdict ("worth it / not worth it", build costs,
   effects on end-to-end SSH and on running your own edge) supported by
   the evidence in the file? Mark what is inference. Where the verdict
   leans toward change or toward no change beyond its evidence, say so and
   rewrite the sentence to what the evidence carries. Nobody has decided
   anything; neither "keep" nor "change" is the expected answer.

Edit only the file you were given. Append a section "Verification":
citations checked, numbers re-fetched, each claim changed (old, new, one
line each), and what stays unverified. Return to the lead at most 15
lines: the counts, every changed claim that touches a verdict, and
whether the file's verdict stands.
