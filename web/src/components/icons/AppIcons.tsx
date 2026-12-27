import React from 'react'
import {
  Activity as LActivity,
  AlertTriangle as LAlertTriangle,
  Archive as LArchive,
  ArrowDown as LArrowDown,
  ArrowLeft as LArrowLeft,
  ArrowLeftRight as LArrowLeftRight,
  ArrowRight as LArrowRight,
  ArrowUp as LArrowUp,
  Braces as LBraces,
  Captions as LCaptions,
  Check as LCheck,
  ChevronDown as LChevronDown,
  ChevronRight as LChevronRight,
  Clapperboard as LClapperboard,
  Clock as LClock,
  CloudUpload as LCloudUpload,
  Copy as LCopy,
  Dices as LDices,
  Disc3 as LDisc3,
  Download as LDownload,
  Eraser as LEraser,
  FileCode2 as LFileCode2,
  FilePlus2 as LFilePlus2,
  Files as LFiles,
  Film as LFilm,
  Filter as LFilter,
  Folder as LFolder,
  HardDrive as LHardDrive,
  Image as LImage,
  Info as LInfo,
  Languages as LLanguages,
  Link2 as LLink2,
  ListChecks as LListChecks,
  MonitorPlay as LMonitorPlay,
  Pencil as LPencil,
  Play as LPlay,
  Plug as LPlug,
  Plus as LPlus,
  Puzzle as LPuzzle,
  RefreshCw as LRefreshCw,
  RotateCcw as LRotateCcw,
  Search as LSearch,
  Settings as LSettings,
  ShieldCheck as LShieldCheck,
  SlidersHorizontal as LSlidersHorizontal,
  Square as LSquare,
  TextCursorInput as LTextCursorInput,
  Timer as LTimer,
  Trash2 as LTrash2,
  Tv as LTv,
  Type as LType,
  X as LX,
} from 'lucide-react'
import {
  IconActivity as TActivity,
  IconAlertTriangle as TAlertTriangle,
  IconArchive as TArchive,
  IconArrowDown as TArrowDown,
  IconArrowLeft as TArrowLeft,
  IconArrowRight as TArrowRight,
  IconArrowUp as TArrowUp,
  IconArrowsLeftRight as TArrowsLeftRight,
  IconBraces as TBraces,
  IconCheck as TCheck,
  IconChevronDown as TChevronDown,
  IconChevronRight as TChevronRight,
  IconClock as TClock,
  IconCloudUpload as TCloudUpload,
  IconCopy as TCopy,
  IconCursorText as TCursorText,
  IconDice5 as TDice5,
  IconDisc as TDisc,
  IconDownload as TDownload,
  IconEraser as TEraser,
  IconFileCode as TFileCode,
  IconFilePlus as TFilePlus,
  IconFiles as TFiles,
  IconFilter as TFilter,
  IconFolder as TFolder,
  IconLanguage as TLanguage,
  IconLink as TLink,
  IconListCheck as TListCheck,
  IconMovie as TMovie,
  IconPencil as TPencil,
  IconPhoto as TPhoto,
  IconPlayerPlay as TPlayerPlay,
  IconPlayerStop as TPlayerStop,
  IconPlug as TPlug,
  IconPlus as TPlus,
  IconPuzzle as TPuzzle,
  IconRefresh as TRefresh,
  IconRotate as TRotate,
  IconSearch as TSearch,
  IconServer as TServer,
  IconSettings as TSettings,
  IconShieldCheck as TShieldCheck,
  IconAdjustmentsHorizontal as TAdjustmentsHorizontal,
  IconSubtitles as TSubtitles,
  IconHourglass as TTimer,
  IconTrash as TTrash,
  IconDeviceTvOld as TTv,
  IconTypography as TTypography,
  IconVideo as TVideo,
  IconX as TX,
  IconInfoCircle as TInfoCircle,
  IconDeviceTv as TDeviceTv,
} from '@tabler/icons-react'
import { useApp } from '@/data/store'

export type AppIconProps = {
  className?: string
  'aria-hidden'?: boolean
}

export type AppIconComponent = React.FC<AppIconProps>

function makeIcon(LucideComp: React.ComponentType<any>, TablerComp: React.ComponentType<any>): AppIconComponent {
  return function UnifiedIcon({ className, ...rest }: AppIconProps) {
    const { iconPack } = useApp()
    if (iconPack === 'tabler') {
      return <TablerComp className={className} stroke={1.5} {...rest} />
    }
    return <LucideComp className={className} strokeWidth={1.75} {...rest} />
  }
}

/** Minimal single-stroke geometric Cirro mark (no weather/fog clipart vibe). */
export const BrandMark: AppIconComponent = ({ className }) => {
  const { iconPack } = useApp()
  const sw = iconPack === 'tabler' ? 1.6 : 1.85
  return (
    <svg
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={sw}
      strokeLinecap="round"
      strokeLinejoin="round"
      className={className}
      aria-hidden="true"
    >
      <path d="M5.5 14.5h11a3.5 3.5 0 0 0 .5-6.96A5.5 5.5 0 0 0 6.5 9.2 3 3 0 0 0 5.5 14.5Z" />
      <path d="M7.5 18h7.5" />
    </svg>
  )
}

/* Navigation & Common Actions */
export const IconTasks = makeIcon(LListChecks, TListCheck)
export const IconFiles = makeIcon(LFolder, TFolder)
export const IconPlugins = makeIcon(LPuzzle, TPuzzle)
export const IconLogs = makeIcon(LActivity, TActivity)
export const IconSettings = makeIcon(LSettings, TSettings)

export const IconArrowLeft = makeIcon(LArrowLeft, TArrowLeft)
export const IconArrowRight = makeIcon(LArrowRight, TArrowRight)
export const IconArrowUp = makeIcon(LArrowUp, TArrowUp)
export const IconArrowDown = makeIcon(LArrowDown, TArrowDown)
export const IconChevronDown = makeIcon(LChevronDown, TChevronDown)
export const IconChevronRight = makeIcon(LChevronRight, TChevronRight)
export const IconCheck = makeIcon(LCheck, TCheck)
export const IconClose = makeIcon(LX, TX)
export const IconPlus = makeIcon(LPlus, TPlus)
export const IconSearch = makeIcon(LSearch, TSearch)
export const IconEdit = makeIcon(LPencil, TPencil)
export const IconTrash = makeIcon(LTrash2, TTrash)
export const IconCopy = makeIcon(LCopy, TCopy)
export const IconDownload = makeIcon(LDownload, TDownload)
export const IconPlay = makeIcon(LPlay, TPlayerPlay)
export const IconStop = makeIcon(LSquare, TPlayerStop)
export const IconUndo = makeIcon(LRotateCcw, TRotate)
export const IconRefresh = makeIcon(LRefreshCw, TRefresh)
export const IconInfo = makeIcon(LInfo, TInfoCircle)
export const IconWarning = makeIcon(LAlertTriangle, TAlertTriangle)
export const IconLink = makeIcon(LLink2, TLink)
export const IconBraces = makeIcon(LBraces, TBraces)
export const IconDice = makeIcon(LDices, TDice5)

/* Storage, Media & System */
export const IconStorage = makeIcon(LHardDrive, TServer)
export const IconArchive = makeIcon(LArchive, TArchive)
export const IconPlug = makeIcon(LPlug, TPlug)
export const IconShield = makeIcon(LShieldCheck, TShieldCheck)
export const IconSliders = makeIcon(LSlidersHorizontal, TAdjustmentsHorizontal)
export const IconMonitorPlay = makeIcon(LMonitorPlay, TDeviceTv)
export const IconTv = makeIcon(LTv, TTv)
export const IconSubtitle = makeIcon(LCaptions, TSubtitles)

/* Workflow Nodes & Built-in Plugins (zero AI sparkle/wand/flag clipart) */
export const IconTrigger = makeIcon(LClock, TClock)
export const IconFileSync = makeIcon(LCloudUpload, TCloudUpload)
export const IconStrm = makeIcon(LFilm, TVideo)
export const IconSidecar = makeIcon(LFiles, TFiles)
export const IconScrape = makeIcon(LClapperboard, TMovie)
export const IconComplete = makeIcon(LFilePlus2, TFilePlus)
export const IconTranslate = makeIcon(LLanguages, TLanguage)
export const IconCover = makeIcon(LImage, TPhoto)
export const IconStrmRename = makeIcon(LFileCode2, TFileCode)
export const IconRewrite = makeIcon(LArrowLeftRight, TArrowsLeftRight)
export const IconDisc = makeIcon(LDisc3, TDisc)
export const IconFilenameFix = makeIcon(LType, TTypography)
export const IconFilter = makeIcon(LFilter, TFilter)
export const IconRateLimit = makeIcon(LTimer, TTimer)
export const IconCleanup = makeIcon(LEraser, TEraser)
export const IconAudit = makeIcon(LActivity, TActivity)
export const IconRename = makeIcon(LTextCursorInput, TCursorText)
