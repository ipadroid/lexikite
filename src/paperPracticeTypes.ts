import type { PracticeMode, PracticeScope, QuestionFeedback, QuestionPrompt } from "./practiceQuestionModel";

export type PaperConfig = {
  title: string;
  collectionId: string;
  scope: PracticeScope;
  selection: "random" | "manual";
  cardIds?: string[];
  counts: Partial<Record<PracticeMode, number>>;
};
export type PaperPreview = { previewHash: string; questions: { cardId: string; mode: PracticeMode; text: string }[] };
export type RunSummary = {
  id: string; title: string; collectionName: string; updatedAt: string;
  total: number; answered: number; retryOf?: string;
};
export type PracticeRun = RunSummary & {
  question?: QuestionPrompt;
  scores?: { mode: PracticeMode; total: number; correct: number }[];
  review?: { position: number; mode: PracticeMode; answer: string; feedback: PaperFeedback }[];
  retry: number;
};
type PaperFeedback = Omit<QuestionFeedback, "result"> & { result: QuestionFeedback["result"] | "completed" };
export type PracticeResult = { feedback: PaperFeedback; run: PracticeRun };
