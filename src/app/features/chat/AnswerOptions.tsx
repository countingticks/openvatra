import { useId, useState } from 'react'
import { Settings2 } from 'lucide-react'
import type { ChatOptions } from '@app/core/generated'
import { useModels } from '@app/features/models'
import { Hint } from '@app/ui/Hint'
import { InstructionsField } from '@app/ui/InstructionsField'
import { Label } from '@app/ui/label'
import { Popover, PopoverContent, PopoverTrigger } from '@app/ui/popover'
import { SegmentedControl } from '@app/ui/SegmentedControl'
import { Switch } from '@app/ui/switch'
import { defaultChatOptions, sameOptions } from './chatOptions'
import { useChatOptions } from './useChatOptions'

const efforts = [
  { value: 'low', label: 'Low' },
  { value: 'medium', label: 'Medium' },
  { value: 'high', label: 'High' }
] as const

const presets = [
  { value: 'default', label: 'Default' },
  { value: 'precise', label: 'Precise' },
  { value: 'creative', label: 'Creative' }
] as const

const presetHints: Record<ChatOptions['preset'], string> = {
  default: "The model's own settings",
  precise: 'Steadier, more literal answers',
  creative: 'Looser, more varied answers'
}

/** The button left of the model button: how this chat answers (thinking, effort, style, instructions). */
export function AnswerOptions({
  chatId,
  model,
  answering
}: {
  chatId: string | undefined
  model: string | null
  answering: boolean
}): React.JSX.Element {
  const ids = { thinking: useId(), effort: useId(), preset: useId(), presetHint: useId(), text: useId() }
  const { options, set } = useChatOptions(chatId)
  const [failed, setFailed] = useState(false)
  const thinking = useModels().find((entry) => entry.id === model)?.thinking ?? {
    mode: 'none',
    effort: false
  }
  const changed = !sameOptions(options, defaultChatOptions)
  const showEffort = thinking.effort && (thinking.mode === 'always' || options.thinking)

  function change(next: ChatOptions): void {
    set(next).then(
      () => setFailed(false),
      () => setFailed(true)
    )
  }

  return (
    <Popover>
      <Hint label="Answer options">
        <PopoverTrigger
          aria-label={changed ? 'Answer options (changed)' : 'Answer options'}
          aria-haspopup="dialog"
          className="relative flex size-7 items-center justify-center rounded-sm text-muted-foreground outline-none hover:bg-accent hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring data-popup-open:bg-accent data-popup-open:text-foreground"
        >
          <Settings2 aria-hidden className="size-4" />
          {changed && <span aria-hidden className="absolute top-1 right-1 size-1.5 rounded-full bg-brand" />}
        </PopoverTrigger>
      </Hint>
      <PopoverContent side="top" align="end" aria-label="Answer options" className="w-[300px] gap-3">
        {thinking.mode === 'toggle' && (
          <div className="flex items-center justify-between gap-3">
            <Label htmlFor={ids.thinking} className="text-[13px]">
              Thinking
            </Label>
            <Switch
              id={ids.thinking}
              checked={options.thinking}
              onCheckedChange={(checked) => change({ ...options, thinking: checked })}
            />
          </div>
        )}
        {thinking.mode === 'always' && (
          <p className="text-[12.5px] text-muted-foreground">This model always thinks first</p>
        )}
        {showEffort && (
          <div className="flex items-center justify-between gap-3">
            <span id={ids.effort} className="text-[13px] font-medium">
              Effort
            </span>
            <SegmentedControl
              labelledBy={ids.effort}
              value={options.effort}
              options={efforts}
              onChange={(effort) => change({ ...options, effort })}
            />
          </div>
        )}
        <div className="flex flex-col gap-1.5">
          <span id={ids.preset} className="text-[13px] font-medium">
            Response style
          </span>
          <SegmentedControl
            labelledBy={ids.preset}
            value={options.preset}
            options={presets}
            onChange={(preset) => change({ ...options, preset })}
          />
          <p id={ids.presetHint} className="text-xs text-muted-foreground">
            {presetHints[options.preset]}
          </p>
        </div>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={ids.text} className="text-[13px]">
            Instructions for this chat
          </Label>
          <InstructionsField
            id={ids.text}
            value={options.instructions}
            onCommit={(instructions) => change({ ...options, instructions })}
          />
        </div>
        {failed && (
          <p role="alert" className="text-xs text-destructive">
            {"Couldn't save. Try again."}
          </p>
        )}
        {answering && <p className="text-xs text-muted-foreground">Applies from your next message</p>}
      </PopoverContent>
    </Popover>
  )
}
