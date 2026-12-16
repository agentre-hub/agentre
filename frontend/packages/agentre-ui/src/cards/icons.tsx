import type { LucideIcon } from "lucide-react";
import {
  AlertTriangle,
  Archive,
  ArrowUpRight,
  BarChart3,
  Bell,
  BookOpen,
  Calendar,
  Check,
  ChevronDown,
  Clock,
  Code,
  Database,
  Dices,
  Download,
  Eye,
  File,
  FileText,
  Folder,
  Globe,
  HardDrive,
  Image,
  Info,
  Key,
  Layers,
  Lightbulb,
  ListTodo,
  Loader2,
  Lock,
  Mail,
  Pencil,
  RotateCw,
  Server,
  SlidersHorizontal,
  Star,
  Table,
  Terminal,
  User,
  X,
} from "lucide-react";
import type * as React from "react";

import { cn } from "../lib/utils";

const CARD_LUCIDE_ICONS: Readonly<Record<string, LucideIcon>> = {
  check: Check,
  alert: AlertTriangle,
  clock: Clock,
  user: User,
  doc: FileText,
  file: File,
  star: Star,
  info: Info,
  folder: Folder,
  table: Table,
  code: Code,
  globe: Globe,
  mail: Mail,
  cal: Calendar,
  bell: Bell,
  lock: Lock,
  key: Key,
  server: Server,
  chart: BarChart3,
  tasks: ListTodo,
  image: Image,
  dl: Download,
  retry: RotateCw,
  book: BookOpen,
  term: Terminal,
  bulb: Lightbulb,
  layers: Layers,
  archive: Archive,
  storage: HardDrive,
  backup: Database,
  close: X,
  dice: Dices,
  down: ChevronDown,
  edit: Pencil,
  eye: Eye,
  gear: SlidersHorizontal,
  out: ArrowUpRight,
  spin: Loader2,
};

export function renderCardIcon(
  name: string,
  props: { size: number; w?: number; className?: string },
): React.ReactNode {
  const IconComponent = CARD_LUCIDE_ICONS[name];
  if (!IconComponent) return undefined;
  return (
    <IconComponent
      size={props.size}
      strokeWidth={props.w ?? 1.7}
      className={cn("i", props.className)}
      aria-hidden="true"
    />
  );
}
