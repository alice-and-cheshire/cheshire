// Package rutext is Russian text for the ear and for comparisons: numbers, dates, units and signs
// in words (Normalize), cleanup of the model's answer for synthesis (Speech), sentence splitting
// (SplitSentences), word comparison ignoring case and «ё» (Fold, Words, WordMatch), names of
// months and weekdays, the word form for a number (PluralForm), wake names.
//
// Pure functions without dependencies: the hub, the agent, speech clients and integrations use them, and
// none of them pulls in another (docs/architecture-review/boundaries.md, the text layer).
package rutext
