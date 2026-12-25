import {
  ChevronDown,
  ChevronRight,
  Columns2,
  Copy,
  ExternalLink,
  Eye,
  FolderOpen,
} from "lucide-react";
import * as React from "react";

import { useUiTranslation } from "../i18n";
import { ContextMenuItem, ContextMenuSeparator } from "../ui/context-menu";
import { DropdownMenuItem, DropdownMenuSeparator } from "../ui/dropdown-menu";

export type RowMenuModel = {
  kind: "file" | "dir";
  previewPath: string | null;
  absPath: string | null;
  relPath: string;
  name: string;
  expanded: boolean;
  onToggle: () => void;
  onPreview: (() => void) | null;
  onPreviewInNewTab: (() => void) | null;
  onOpenWith: (() => void) | null;
  onReveal: (() => void) | null;
  onCopy: (text: string) => void;
};

export type RowMenuParts = {
  Item: React.ComponentType<{
    onSelect?: (event: Event) => void;
    children: React.ReactNode;
  }>;
  Separator: React.ComponentType<Record<string, never>>;
};

export const CONTEXT_MENU_PARTS: RowMenuParts = {
  Item: ContextMenuItem,
  Separator: ContextMenuSeparator,
};

export const DROPDOWN_MENU_PARTS: RowMenuParts = {
  Item: DropdownMenuItem,
  Separator: DropdownMenuSeparator,
};

export function RowMenu({
  model,
  parts,
}: {
  model: RowMenuModel;
  parts: RowMenuParts;
}) {
  const { t } = useUiTranslation();
  const { Item, Separator } = parts;
  const { absPath, onPreview, onPreviewInNewTab, onOpenWith, onReveal } = model;

  const copyAbsPath =
    absPath === null
      ? []
      : [
          <Item key="copyAbs" onSelect={() => model.onCopy(absPath)}>
            <Copy />
            <span>{t("workspace.row.copyAbsPath")}</span>
          </Item>,
        ];

  const reveal =
    onReveal === null
      ? []
      : [
          <Item key="reveal" onSelect={() => onReveal()}>
            <FolderOpen />
            <span>{t("workspace.row.reveal")}</span>
          </Item>,
        ];

  const previewItems: React.ReactNode[] = [];
  if (model.previewPath !== null) {
    if (onPreview !== null) {
      previewItems.push(
        <Item key="preview" onSelect={() => onPreview()}>
          <Eye />
          <span>{t("workspace.row.preview")}</span>
        </Item>,
      );
    }
    if (onPreviewInNewTab !== null) {
      previewItems.push(
        <Item key="previewNewTab" onSelect={() => onPreviewInNewTab()}>
          <Columns2 />
          <span>{t("workspace.row.previewInNewTab")}</span>
        </Item>,
      );
    }
  }

  const externalItems: React.ReactNode[] = [];
  if (onOpenWith !== null) {
    externalItems.push(
      <Item key="openWith" onSelect={() => onOpenWith()}>
        <ExternalLink />
        <span>{t("workspace.row.openWith")}</span>
      </Item>,
    );
  }
  externalItems.push(...reveal);

  const groups: React.ReactNode[][] =
    model.kind === "dir"
      ? [
          [
            <Item key="toggle" onSelect={() => model.onToggle()}>
              {model.expanded ? <ChevronDown /> : <ChevronRight />}
              <span>
                {model.expanded
                  ? t("workspace.row.collapse")
                  : t("workspace.row.expand")}
              </span>
            </Item>,
          ],
          reveal,
          [
            <Item key="copyRel" onSelect={() => model.onCopy(model.relPath)}>
              <Copy />
              <span>{t("workspace.row.copyRelPath")}</span>
            </Item>,
            ...copyAbsPath,
          ],
        ]
      : [
          previewItems,
          externalItems,
          [
            <Item key="copyRel" onSelect={() => model.onCopy(model.relPath)}>
              <Copy />
              <span>{t("workspace.row.copyRelPath")}</span>
            </Item>,
            ...copyAbsPath,
            <Item key="copyName" onSelect={() => model.onCopy(model.name)}>
              <Copy />
              <span>{t("workspace.row.copyFileName")}</span>
            </Item>,
          ],
        ];

  const filled = groups.filter((group) => group.length > 0);
  return (
    <>
      {filled.map((group, index) => (
        <React.Fragment key={index}>
          {index > 0 ? <Separator /> : null}
          {group}
        </React.Fragment>
      ))}
    </>
  );
}
