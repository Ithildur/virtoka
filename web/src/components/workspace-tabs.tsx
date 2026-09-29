import { Tabs } from "@heroui/react/tabs";
import type { Key, ReactNode } from "react";

type WorkspaceTab<T extends string> = {
  id: T;
  label: string;
};

export function WorkspaceTabs<T extends string>({
  ariaLabel,
  items,
  selectedKey,
  children,
  panelClassName = "mt-3 grid min-w-0 gap-3",
  onSelectionChange,
}: {
  ariaLabel: string;
  items: readonly WorkspaceTab<T>[];
  selectedKey: T;
  children: ReactNode;
  panelClassName?: string;
  onSelectionChange: (key: Key) => void;
}) {
  return <Tabs className="min-w-0" selectedKey={selectedKey} variant="secondary" onSelectionChange={onSelectionChange}>
    <Tabs.ListContainer className="workspace-tabs sticky z-20 min-w-0 bg-background">
      <Tabs.List aria-label={ariaLabel}>
        {items.map((item) => <Tabs.Tab className="w-auto shrink-0 whitespace-nowrap px-3" id={item.id} key={item.id}>{item.label}<Tabs.Indicator /></Tabs.Tab>)}
      </Tabs.List>
    </Tabs.ListContainer>
    <Tabs.Panel className={panelClassName} id={selectedKey}>{children}</Tabs.Panel>
  </Tabs>;
}
