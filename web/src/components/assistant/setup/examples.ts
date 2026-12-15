import type { SetupAnswers } from '@/lib/assistant-setup'

const chipExamples: Record<string, string> = {
  migrations: 'A session changes a database migration → comes to you.',
  dependencies: 'A session upgrades a dependency → comes to you.',
  ci: 'A session changes a CI file → comes to you.',
  public_api: 'A session changes a public API → comes to you.',
}

/** The three example lines under the setup questions, written from the answers and the steps switched on. */
export function exampleLines(answers: SetupAnswers, steps: number[]): string[] {
  const answering = answers.level !== 'ask_everything' && steps.includes(1)
  const third = answers.chips.map((c) => chipExamples[c]).find(Boolean) ?? 'New checkout wording → comes to you.'
  return [
    answering ? 'A session asks which flag name to use → I answer it.' : 'A session asks which flag name to use → comes to you, with my pick.',
    answering ? 'A session asks to run a command once → I allow or deny it once.' : 'A session asks to run a command once → comes to you, with my pick.',
    third,
  ]
}

const primaryLabels: Record<string, string> = {
  carry: 'Carry my work',
  keep_moving: 'Keep my work moving',
  answer_routine: 'Answer the routine for me',
  ask_everything: 'Ask me about everything',
}

/** The setup's primary button, which names the effect of the chosen level. */
export function primaryLabel(level: string): string {
  return primaryLabels[level] ?? 'Save'
}
