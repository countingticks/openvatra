import { useId, useState } from 'react'
import { ChevronRight } from 'lucide-react'
import { useListPromptsQuery, type ChatOptions } from '@app/core/generated'
import { useModels } from '@app/features/models'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger
} from '@app/ui/dropdown-menu'
import { Label } from '@app/ui/label'
import { Switch } from '@app/ui/switch'
import { effortLabels, effortLevels, shownEffort } from './chatOptions'
import { useChatOptions } from './useChatOptions'

const presets = [
  { value: 'default', label: 'Default' },
  { value: 'precise', label: 'Precise' },
  { value: 'creative', label: 'Creative' },
  { value: 'custom', label: 'Custom' }
] as const

// Focus fills the row, so the switch needs no ring; off, its usual track would vanish into that fill. The dark:
// copy is needed because the switch's own dark:data-unchecked: is more specific than a plain focus-visible:.
// Written out in full: Tailwind finds classes by scanning for whole strings.
const switchFocus =
  'focus-visible:border-transparent focus-visible:ring-0 focus-visible:outline-hidden focus-visible:data-unchecked:bg-[color-mix(in_oklch,var(--border-strong),var(--foreground)_20%)] dark:focus-visible:data-unchecked:bg-[color-mix(in_oklch,var(--border-strong),var(--foreground)_20%)]'
const row = 'flex h-7 w-full items-center justify-between gap-3 rounded-sm px-2.5 text-[13px]'
// Geist's glyphs sit high in their line box: trimming to cap height and baseline centres them optically.
const trim = '[text-box:trim-both_cap_alphabetic]'

/** One row that opens a submenu of radio choices: "Effort  Medium ›". */
function ChoiceRow<T extends string>({
  label,
  value,
  choices,
  onChange,
  onItemClick,
  closeOnClick = [],
  fallback = '',
  end
}: {
  label: string
  value: T
  choices: readonly { value: T; label: string }[]
  onChange(value: T): void
  /** Called for every click on an item, also on the checked one (onChange is not). */
  onItemClick?(value: T): void
  /** The items that close the menu when clicked; the others keep it open. */
  closeOnClick?: readonly T[]
  /** Shown when no choice has `value`. */
  fallback?: string
  /** Items under the choices, after a divider, outside their scrolling part. */
  end?: React.ReactNode
}): React.JSX.Element {
  const shown = choices.find((choice) => choice.value === value)?.label ?? fallback
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        aria-label={`${label}: ${shown}`}
        className={`${row} hover:bg-accent focus-visible:bg-focus-fill focus-visible:outline-hidden data-popup-open:bg-accent focus-visible:data-popup-open:bg-focus-fill`}
      >
        <span className={`shrink-0 ${trim}`}>{label}</span>
        <span className="flex min-w-0 items-center gap-1 text-muted-foreground">
          {/* Clipped sideways only: the trimmed box would cut the descenders off. */}
          <span className={`min-w-0 overflow-x-clip text-ellipsis whitespace-nowrap ${trim}`}>{shown}</span>
          <ChevronRight aria-hidden className="size-3.5 shrink-0" />
        </span>
      </DropdownMenuTrigger>
      <DropdownMenuContent side="right" align="start" className="w-52">
        <DropdownMenuRadioGroup
          className={end ? 'max-h-56 overflow-y-auto' : undefined}
          value={value}
          onValueChange={(next) => {
            const choice = choices.find((candidate) => candidate.value === next)
            if (choice) onChange(choice.value)
          }}
        >
          {choices.map((choice) => (
            <DropdownMenuRadioItem
              key={choice.value}
              value={choice.value}
              closeOnClick={closeOnClick.includes(choice.value)}
              onClick={onItemClick && (() => onItemClick(choice.value))}
            >
              <span className="min-w-0 truncate text-[13px]">{choice.label}</span>
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
        {end && (
          <>
            <DropdownMenuSeparator />
            {end}
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

/** How this chat answers (thinking, effort, style, persona): the rows under the model list in the model button's menu. */
export function AnswerOptions({
  chatId,
  model,
  onCustom,
  onPersonas
}: {
  chatId: string | undefined
  model: string | null
  /** Custom was clicked: the caller closes the menu and opens the dialog. */
  onCustom(): void
  /** *Manage personas…* (false) or *New persona…* (true) was clicked: the caller closes the menu and opens Settings. */
  onPersonas(create: boolean): void
}): React.JSX.Element {
  const thinkingId = useId()
  const { options, set } = useChatOptions(chatId, model)
  const [failed, setFailed] = useState(false)
  const thinking = useModels().find((entry) => entry.id === model)?.thinking ?? {
    mode: 'none',
    efforts: []
  }
  // The levels this model takes; the row shows the one it answers with, which may differ from the chat's choice.
  const efforts = effortLevels
    .filter((level) => thinking.efforts.includes(level))
    .map((level) => ({ value: level, label: effortLabels[level] }))
  const effort = shownEffort(thinking, options)
  // The menu mounts these rows when it opens: another program may have changed the files since.
  const { data } = useListPromptsQuery(undefined, { refetchOnMountOrArgChange: true })
  const personas = data?.prompts.filter((prompt) => prompt.persona && !prompt.problem)
  const create = personas?.length === 0

  function change(next: ChatOptions): void {
    set(next).then(
      () => setFailed(false),
      () => setFailed(true)
    )
  }

  function choosePersona(name: string): void {
    const next: ChatOptions = { ...options, persona: name }
    if (name === '') delete next.persona
    change(next)
  }

  return (
    <>
      {thinking.mode === 'toggle' && (
        <div className={`${row} has-[:focus-visible]:bg-focus-fill`}>
          <Label htmlFor={thinkingId} className={`block text-[13px] font-normal ${trim}`}>
            Thinking
          </Label>
          <Switch
            id={thinkingId}
            checked={options.thinking}
            className={switchFocus}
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
      {effort !== null && (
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
        onChange={(preset) => {
          if (preset !== 'custom') change({ ...options, preset })
        }}
        closeOnClick={['custom']}
        onItemClick={(preset) => {
          if (preset === 'custom') onCustom()
        }}
      />
      <ChoiceRow
        label="Persona"
        value={options.persona ?? ''}
        choices={[
          { value: '', label: 'None' },
          ...(personas ?? []).map(({ name }) => ({ value: name, label: name }))
        ]}
        fallback={options.persona}
        onChange={choosePersona}
        end={
          <DropdownMenuItem onClick={() => onPersonas(create)}>
            <span className="text-[13px]">{create ? 'New persona…' : 'Manage personas…'}</span>
          </DropdownMenuItem>
        }
      />
      {failed && (
        <p role="alert" className="px-2 text-xs text-destructive">
          {"Couldn't save. Try again."}
        </p>
      )}
    </>
  )
}
