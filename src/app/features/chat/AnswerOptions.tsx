import { useId, useState } from 'react'
import { ChevronRight } from 'lucide-react'
import type { ChatOptions } from '@app/core/generated'
import { useModels } from '@app/features/models'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger
} from '@app/ui/dropdown-menu'
import { Label } from '@app/ui/label'
import { Switch } from '@app/ui/switch'
import { effortFor, effortLevels } from './chatOptions'
import { useChatOptions } from './useChatOptions'

const effortLabels: Record<ChatOptions['effort'], string> = {
  low: 'Low',
  medium: 'Medium',
  high: 'High',
  xhigh: 'Extra high',
  max: 'Max'
}

const presets = [
  { value: 'default', label: 'Default', hint: "The model's own settings" },
  { value: 'precise', label: 'Precise', hint: 'Steadier, more literal answers' },
  { value: 'creative', label: 'Creative', hint: 'Looser, more varied answers' }
] as const

const row = 'flex h-7 w-full items-center justify-between gap-3 rounded-sm px-2.5 text-[13px]'
// Geist's glyphs sit high in their line box: trimming to cap height and baseline centres them optically.
const trim = '[text-box:trim-both_cap_alphabetic]'

/** One row that opens a submenu of radio choices: "Effort  Medium ›". */
function ChoiceRow<T extends string>({
  label,
  value,
  choices,
  onChange
}: {
  label: string
  value: T
  choices: readonly { value: T; label: string; hint?: string }[]
  onChange(value: T): void
}): React.JSX.Element {
  const shown = choices.find((choice) => choice.value === value)?.label ?? ''
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        aria-label={`${label}: ${shown}`}
        className={`${row} outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring data-popup-open:bg-accent`}
      >
        <span className={trim}>{label}</span>
        <span className="flex items-center gap-1 text-muted-foreground">
          <span className={trim}>{shown}</span>
          <ChevronRight aria-hidden className="size-3.5" />
        </span>
      </DropdownMenuTrigger>
      <DropdownMenuContent side="right" align="start" className="w-52">
        <DropdownMenuRadioGroup
          value={value}
          onValueChange={(next) => {
            const choice = choices.find((candidate) => candidate.value === next)
            if (choice) onChange(choice.value)
          }}
        >
          {choices.map((choice) => (
            <DropdownMenuRadioItem key={choice.value} value={choice.value}>
              <span className="flex flex-col">
                <span className="text-[13px]">{choice.label}</span>
                {choice.hint && <span className="text-xs text-muted-foreground">{choice.hint}</span>}
              </span>
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

/** How this chat answers (thinking, effort, style): the rows under the model list in the model button's menu. */
export function AnswerOptions({
  chatId,
  model
}: {
  chatId: string | undefined
  model: string | null
}): React.JSX.Element {
  const thinkingId = useId()
  const { options, set } = useChatOptions(chatId)
  const [failed, setFailed] = useState(false)
  const thinking = useModels().find((entry) => entry.id === model)?.thinking ?? {
    mode: 'none',
    efforts: []
  }
  // The levels this model takes; the row shows the one it answers with, which may differ from the chat's choice.
  const efforts = effortLevels
    .filter((level) => thinking.efforts.includes(level))
    .map((level) => ({ value: level, label: effortLabels[level] }))
  const effort = effortFor(thinking.efforts, options.effort)
  const thinks = thinking.mode === 'always' || options.thinking

  function change(next: ChatOptions): void {
    set(next).then(
      () => setFailed(false),
      () => setFailed(true)
    )
  }

  return (
    <>
      {thinking.mode === 'toggle' && (
        <div className={row}>
          <Label htmlFor={thinkingId} className={`block text-[13px] font-normal ${trim}`}>
            Thinking
          </Label>
          <Switch
            id={thinkingId}
            checked={options.thinking}
            onCheckedChange={(checked) => change({ ...options, thinking: checked })}
          />
        </div>
      )}
      {thinking.mode === 'always' && (
        <div className={row}>
          <span className={trim}>Thinking</span>
          <span className={`text-muted-foreground ${trim}`}>Always</span>
        </div>
      )}
      {thinks && effort !== null && (
        <ChoiceRow
          label="Effort"
          value={effort}
          choices={efforts}
          onChange={(next) => change({ ...options, effort: next })}
        />
      )}
      <ChoiceRow
        label="Style"
        value={options.preset}
        choices={presets}
        onChange={(preset) => change({ ...options, preset })}
      />
      {failed && (
        <p role="alert" className="px-2 text-xs text-destructive">
          {"Couldn't save. Try again."}
        </p>
      )}
    </>
  )
}
