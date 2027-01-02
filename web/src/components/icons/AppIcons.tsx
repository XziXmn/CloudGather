import React from 'react'
import {
  IconActivity as TActivity,
  IconAdjustmentsHorizontal as TAdjustmentsHorizontal,
  IconAlertTriangle as TAlertTriangle,
  IconArrowDown as TArrowDown,
  IconArrowLeft as TArrowLeft,
  IconArrowRight as TArrowRight,
  IconArrowUp as TArrowUp,
  IconArrowsLeftRight as TArrowsLeftRight,
  IconBell as TBell,
  IconBolt as TBolt,
  IconBraces as TBraces,
  IconBrandTelegram as TBrandTelegram,
  IconCalendarEvent as TCalendarEvent,
  IconCheck as TCheck,
  IconChevronDown as TChevronDown,
  IconChevronRight as TChevronRight,
  IconClock as TClock,
  IconCloudDataConnection as TCloudDataConnection,
  IconCloudDownload as TCloudDownload,
  IconCloudUpload as TCloudUpload,
  IconCopy as TCopy,
  IconCornerDownRight as TCornerDownRight,
  IconCursorText as TCursorText,
  IconDatabaseExport as TDatabaseExport,
  IconDatabaseSearch as TDatabaseSearch,
  IconDeviceTv as TDeviceTv,
  IconDice5 as TDice5,
  IconDisc as TDisc,
  IconDownload as TDownload,
  IconEraser as TEraser,
  IconEye as TEye,
  IconEyeOff as TEyeOff,
  IconFileCode as TFileCode,
  IconFilePlus as TFilePlus,
  IconFileSymlink as TFileSymlink,
  IconFileText as TFileText,
  IconFiles as TFiles,
  IconFilter as TFilter,
  IconFolder as TFolder,
  IconFolderFilled as TFolderFilled,
  IconGlobe as TGlobe,
  IconHomeFilled as THomeFilled,
  IconHourglass as THourglass,
  IconInfoCircle as TInfoCircle,
  IconLanguage as TLanguage,
  IconLayoutGrid as TLayoutGrid,
  IconLink as TLink,
  IconList as TList,
  IconListCheck as TListCheck,
  IconMagnet as TMagnet,
  IconMovie as TMovie,
  IconPencil as TPencil,
  IconPhoto as TPhoto,
  IconPlayerPause as TPlayerPause,
  IconPlayerPlay as TPlayerPlay,
  IconPlayerStop as TPlayerStop,
  IconPlug as TPlug,
  IconPlus as TPlus,
  IconPuzzle as TPuzzle,
  IconRadar as TRadar,
  IconRefresh as TRefresh,
  IconRotate as TRotate,
  IconRoute as TRoute,
  IconRss as TRss,
  IconSearch as TSearch,
  IconServer as TServer,
  IconSettings as TSettings,
  IconShare as TShare,
  IconShieldCheck as TShieldCheck,
  IconSparkles as TSparkles,
  IconSubtitles as TSubtitles,
  IconTrash as TTrash,
  IconDeviceTvOld as TTv,
  IconTypography as TTypography,
  IconWorldSearch as TWorldSearch,
  IconX as TX,
} from '@tabler/icons-react'

export type AppIconProps = {
  className?: string
  'aria-hidden'?: boolean
}

export type AppIconComponent = React.FC<AppIconProps>

function makeTabler(Comp: React.ComponentType<any>): AppIconComponent {
  return function TablerUnifiedIcon({ className, ...rest }: AppIconProps) {
    return <Comp className={className} stroke={1.5} {...rest} />
  }
}

function makeTablerFilled(Comp: React.ComponentType<any>): AppIconComponent {
  return function TablerFilledIcon({ className, ...rest }: AppIconProps) {
    return <Comp className={className} {...rest} />
  }
}

/* Brand Mark — official Tabler Icons, zero hand-drawn SVG */
export const BrandMark = makeTabler(TCloudDataConnection)

/* Navigation & Common Actions */
export const IconTasks = makeTabler(TListCheck)
export const IconFiles = makeTabler(TFolder)
export const IconFolderFilled = makeTablerFilled(TFolderFilled)
export const IconHomeFilled = makeTablerFilled(THomeFilled)
export const IconList = makeTabler(TList)
export const IconLayoutGrid = makeTabler(TLayoutGrid)
export const IconFileText = makeTabler(TFileText)
export const IconPlugins = makeTabler(TPuzzle)
export const IconLogs = makeTabler(TActivity)
export const IconSettings = makeTabler(TSettings)

export const IconArrowLeft = makeTabler(TArrowLeft)
export const IconArrowRight = makeTabler(TArrowRight)
export const IconArrowUp = makeTabler(TArrowUp)
export const IconArrowDown = makeTabler(TArrowDown)
export const IconCornerDownRight = makeTabler(TCornerDownRight)
export const IconChevronDown = makeTabler(TChevronDown)
export const IconChevronRight = makeTabler(TChevronRight)
export const IconCheck = makeTabler(TCheck)
export const IconClose = makeTabler(TX)
export const IconEye = makeTabler(TEye)
export const IconEyeOff = makeTabler(TEyeOff)
export const IconPlus = makeTabler(TPlus)
export const IconSearch = makeTabler(TSearch)
export const IconEdit = makeTabler(TPencil)
export const IconTrash = makeTabler(TTrash)
export const IconCopy = makeTabler(TCopy)
export const IconDownload = makeTabler(TDownload)
export const IconPlay = makeTabler(TPlayerPlay)
export const IconPause = makeTabler(TPlayerPause)
export const IconStop = makeTabler(TPlayerStop)
export const IconCalendar = makeTabler(TCalendarEvent)
export const IconBell = makeTabler(TBell)
export const IconTelegram = makeTabler(TBrandTelegram)
export const IconCloudDownload = makeTabler(TCloudDownload)
export const IconShare = makeTabler(TShare)
export const IconBolt = makeTabler(TBolt)
export const IconRadar = makeTabler(TRadar)
export const IconUndo = makeTabler(TRotate)
export const IconRefresh = makeTabler(TRefresh)
export const IconInfo = makeTabler(TInfoCircle)
export const IconWarning = makeTabler(TAlertTriangle)
export const IconLink = makeTabler(TLink)
export const IconBraces = makeTabler(TBraces)
export const IconDice = makeTabler(TDice5)

/* Storage, Media & System */
export const IconStorage = makeTabler(TServer)
export const IconArchive = makeTabler(TDatabaseExport)
export const IconPlug = makeTabler(TPlug)
export const IconShield = makeTabler(TShieldCheck)
export const IconSliders = makeTabler(TAdjustmentsHorizontal)
export const IconProxy = makeTabler(TRoute)
export const IconMonitorPlay = makeTabler(TDeviceTv)
export const IconTv = makeTabler(TTv)
export const IconVideoFile = makeTabler(TMovie)
export const IconSubtitle = makeTabler(TSubtitles)
export const IconWorldSearch = makeTabler(TWorldSearch)
export const IconMagnet = makeTabler(TMagnet)
export const IconGlobe = makeTabler(TGlobe)
export const IconRss = makeTabler(TRss)
export const IconSparkles = makeTabler(TSparkles)

/* Workflow Nodes & Built-in Plugins (zero AI clipart) */
export const IconTrigger = makeTabler(TClock)
export const IconFileSync = makeTabler(TCloudUpload)
export const IconStrm = makeTabler(TFileSymlink)
export const IconSidecar = makeTabler(TFiles)
export const IconScrape = makeTabler(TDatabaseSearch)
export const IconComplete = makeTabler(TFilePlus)
export const IconTranslate = makeTabler(TLanguage)
export const IconCover = makeTabler(TPhoto)
export const IconStrmRename = makeTabler(TFileCode)
export const IconRewrite = makeTabler(TArrowsLeftRight)
export const IconDisc = makeTabler(TDisc)
export const IconFilenameFix = makeTabler(TTypography)
export const IconFilter = makeTabler(TFilter)
export const IconRateLimit = makeTabler(THourglass)
export const IconCleanup = makeTabler(TEraser)
export const IconAudit = makeTabler(TActivity)
export const IconRename = makeTabler(TCursorText)
