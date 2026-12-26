/** The last row of a long group: draws the next chats. */
export function ShowMore({ onPress }: { onPress(): void }): React.JSX.Element {
  return (
    <li>
      <button
        type="button"
        onClick={onPress}
        className="w-full rounded-sm py-1.5 pr-8 pl-6 text-left text-[13px] text-muted-foreground hover:bg-sidebar-accent/60 hover:text-sidebar-foreground focus-visible:bg-focus-fill focus-visible:text-foreground focus-visible:outline-hidden"
      >
        Show more
      </button>
    </li>
  )
}
