import { Component, OnDestroy, OnInit, NgZone, ChangeDetectionStrategy, ChangeDetectorRef } from '@angular/core';
import { CdkDragDrop, moveItemInArray } from '@angular/cdk/drag-drop';
import { Observable, Subscription, catchError, mergeMap, of, timer } from 'rxjs';
import { MatDialog } from '@angular/material/dialog';
import { Router, ActivatedRoute } from '@angular/router';
import { TranslateService } from '@ngx-translate/core';

import { NodeService, NodeSection, KnownHealthStatuses } from '../../../services/node.service';
import { Application, Node } from '../../../app.datatypes';
import { AuthService, AuthStates } from '../../../services/auth.service';
import { EditLabelComponent } from '../../layout/edit-label/edit-label.component';
import { StorageService, LabeledElementTypes } from '../../../services/storage.service';
import { TabButtonData, MenuOptionData } from '../../layout/top-bar/top-bar.component';
import { homeTabsData } from 'src/app/utils/home-tabs';
import { visorSwitcherChips } from 'src/app/utils/visor-switcher';
import { SnackbarService } from '../../../services/snackbar.service';
import GeneralUtils from 'src/app/utils/generalUtils';
import { SelectOptionComponent, SelectableOption } from '../../layout/select-option/select-option.component';
import { ClipboardService } from 'src/app/services/clipboard.service';
import { AppConfig } from 'src/app/app.config';
import { FilterProperties, FilterFieldTypes } from 'src/app/utils/filters';
import { SortingModes, SortingColumn, DataSorter } from 'src/app/utils/lists/data-sorter';
import { DataFilterer } from 'src/app/utils/lists/data-filterer';
import { NodeData, UpdateAllComponent } from '../../layout/update-all/update-all.component';
import { BulkRewardAddressChangerComponent, BulkRewardAddressParams, NodeToEditData } from '../../layout/bulk-reward-address-changer/bulk-reward-address-changer.component';
import { MultipleNodeDataService, MultipleNodesBackendData } from 'src/app/services/multiple-node-data.service';
import { PageBaseComponent } from 'src/app/utils/page-base';
import { AppComponent } from 'src/app/app.component';
import { RewardService, VisorRewardData } from 'src/app/services/reward.service';
import { AlertsService } from 'src/app/services/alerts.service';
import { BulkAppActionComponent, BulkAppMode, BulkAppNode } from '../../layout/bulk-app-action/bulk-app-action.component';

// Where the compact-rows and apps-column choices are remembered in this browser.
const compactKey = 'nodeListCompact';
const appsColumnKey = 'nodeListApps';
const collapsedSectionsKey = 'nodeListCollapsedHypervisors';

function loadCollapsedSections(): string[] {
  try {
    const saved = JSON.parse(localStorage.getItem(collapsedSectionsKey) || '[]');

    return Array.isArray(saved) ? saved : [];
  } catch {
    return [];
  }
}

function loadFlag(key: string, fallback: boolean): boolean {
  try {
    const v = localStorage.getItem(key);

    return v === null ? fallback : v === 'true';
  } catch {
    return fallback;
  }
}

/** Major, minor, patch and commits-after-tag of a version like v1.3.103-122-gabc, or null. */
export function versionParts(version: string | undefined): number[] | null {
  const m = /^v?(\d+)\.(\d+)\.(\d+)(?:-(\d+))?/.exec(version || '');

  return m ? [Number(m[1]), Number(m[2]), Number(m[3]), Number(m[4] || 0)] : null;
}

export function compareVersions(a: number[], b: number[]): number {
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i]) {
      return a[i] - b[i];
    }
  }

  return 0;
}

/** True when the app is running or starting (Application.status 1 or 3). */
export function appIsUp(app: Application): boolean {
  return app.status === 1 || app.status === 3;
}

/** Whether the visor runs the named app. */
export function runsApp(node: Node, name: string): boolean {
  return (node.apps || []).some(a => a.name === name && appIsUp(a));
}

/** Every app name configured on any of the visors, sorted. */
export function fleetAppNames(nodes: Node[]): string[] {
  const names = new Set<string>();
  nodes.forEach(n => (n.apps || []).forEach(a => names.add(a.name)));

  return [...names].sort();
}

export interface AppChip {
  name: string;
  running: boolean;
}

/** The visor's apps for the apps column, running ones first. */
export function appChips(node: Node): AppChip[] {
  return (node.apps || [])
    .map(a => {
      return { name: a.name, running: appIsUp(a) };
    })
    .sort((a, b) => Number(b.running) - Number(a.running) || a.name.localeCompare(b.name));
}

/**
 * Page for showing the node list.
 */
@Component({
    selector: 'app-node-list',
    templateUrl: './node-list.component.html',
    styleUrls: ['./node-list.component.scss'],
    standalone: false,
    changeDetection: ChangeDetectionStrategy.OnPush
})
export class NodeListComponent extends PageBaseComponent implements OnInit, OnDestroy {
  // Keys for persisting the server data, to be able to restore the state after navigation.
  private readonly persistentServerDataResponseKey = 'serv-dat-response';

  // Small texts for identifying the list, needed for the helper objects.
  private readonly nodesListId = 'nl';
  private readonly dmsgListId = 'dl';

  // Vars with the data of the columns used for sorting the data.
  hypervisorSortData = new SortingColumn(['isHypervisor'], 'nodes.hypervisor', SortingModes.Boolean);
  stateSortData = new SortingColumn(['online'], 'nodes.state', SortingModes.Boolean);
  labelSortData = new SortingColumn(['label'], 'nodes.label', SortingModes.Text);
  keySortData = new SortingColumn(['localPk'], 'nodes.key', SortingModes.Text);
  versionSortData = new SortingColumn(['version'], 'nodes.version', SortingModes.Text);
  configVersionSortData = new SortingColumn(['configVersion'], 'nodes.config-version', SortingModes.Text);
  dmsgServerSortData = new SortingColumn(['dmsgServerPk'], 'nodes.dmsg-server', SortingModes.Text, ['dmsgServerPk_label']);
  pingSortData = new SortingColumn(['roundTripPing'], 'nodes.ping', SortingModes.Number);
  // New sort columns — text sorts use country code / reward address
  // (no additional data fetch); count sorts use pre-computed counts
  // populated by annotateForSort() below before handing off to the
  // filterer/sorter pipeline.
  ipLocationSortData = new SortingColumn(['countryCode'], 'nodes.ip-location', SortingModes.Text);
  transportsCountSortData = new SortingColumn(['transportsCount'], 'nodes.transports', SortingModes.Number);
  dmsgServerCountSortData = new SortingColumn(['dmsgServerCount'], 'nodes.dmsg-servers', SortingModes.Number);
  servicesCountSortData = new SortingColumn(['servicesCount'], 'nodes.services', SortingModes.Number);
  rewardAddressSortData = new SortingColumn(['rewardsAddress'], 'nodes.reward', SortingModes.Text);

  /**
   * Persistent user-defined ordering. When non-empty, applied after
   * the sorter+filterer so user drag-drop wins over the column sort
   * for the rows the user explicitly arranged. Rows not in the saved
   * order keep the sorter's relative order, appended after the
   * explicit rows. Cleared per-column when the user clicks a column
   * header to sort. Persisted in localStorage under
   * customNodeOrderKey so the order survives reloads.
   */
  customNodeOrder: string[] = [];
  private readonly customNodeOrderKey = 'nl-custom-order';

  private dataSortedSubscription: Subscription;
  private dataFiltererSubscription: Subscription;
  // Objects in charge of sorting and filtering the data.
  dataSorter: DataSorter;
  dataFilterer: DataFilterer;

  loading = true;
  dataSource: Node[] = [];
  tabsData: TabButtonData[] = [];
  // Visor-switcher chips shown in the top bar (one per visor in the list), so the
  // switcher is present on the list page too — click a chip to jump straight to
  // that visor's info page. Built from allNodes in buildSwitcherTabs().
  switcherTabs: TabButtonData[] = [];
  options: MenuOptionData[] = [];
  showDmsgInfo = false;
  showRewardsInfo = false;
  canLogOut = true;

  // Reward data
  rewardDataMap: Map<string, VisorRewardData> = new Map();
  rewardDates: string[] = [];
  rewardDateHeaders: string[] = [];
  rewardDataLoading = false;
  rewardDataLoaded = false;

  // Vars for the pagination functionality.
  // Initialized, not asserted: the template's empty-list message reads
  // allNodes.length while gated only on dataSource.length === 0, which is
  // exactly the pre-first-load state. A definite-assignment `!` there
  // promised an array that does not exist until the first summary arrives,
  // so the branch that exists to say "the list is empty" threw whenever it
  // actually was. dataSource beside it was already initialized this way.
  allNodes: Node[] = [];
  filteredNodes!: Node[];

  // Search box text and quick filter chip, applied after the filter dialog.
  quickSearch = '';
  quickChip: 'all' | 'online' | 'offline' | 'outdated' | 'no-reward' = 'all';
  // How many visors the search box and chip are hiding right now.
  quickFilterHides = 0;
  // The newest version among the listed visors; older ones count as outdated.
  newestVersion: number[] | null = null;
  // One line per visor instead of the per-type transport breakdown.
  compact = loadFlag(compactKey, true);
  // Shows a column with each visor's running and stopped apps.
  showApps = loadFlag(appsColumnKey, false);
  // Only visors running this app are listed when set.
  appFilter = '';
  // The app names configured anywhere in the list, for the app filter.
  appNames: string[] = [];
  // Keys of the visors ticked for a bulk action.
  selected = new Set<string>();
  nodesToShow!: Node[] | null;
  hasOfflineNodes = false;
  numberOfPages = 1;
  currentPage = 1;
  // Used as a helper var, as the URL is read asynchronously.
  currentPageInUrl = 1;

  // Per-hypervisor sections from the tree endpoint (#2633). The
  // flat main table renders sections[0] (local) + every remote
  // visor; sub-sections (sections[1..]) get their own header +
  // compact node list below the main table so operators see each
  // remote hypervisor's directly-connected visors at a glance.
  sections: NodeSection[] = [];
  // Local hypervisor PK — convenience accessor for the title bar
  // (derived from sections[0]). Empty until first data arrives.
  localHypervisorPk = '';

  /**
   * Sub-hypervisor sections (everything beyond the local one).
   * Returns sections[1..] so the template can iterate without
   * needing per-row $index checks. Empty until the tree response
   * lands or when only the local section exists (no remote
   * hypervisors connected). Filtering out `subError` sections is
   * intentionally skipped here — even an unreachable sub-hypervisor
   * is informative to display, with its error rendered inline.
   */
  get subSections(): NodeSection[] {
    return this.sections.length > 1 ? this.sections.slice(1) : [];
  }

  /** Sub-sections whose hypervisor has no row on this page, so they keep a panel of their own. */
  get detachedSections(): NodeSection[] {
    return this.subSections.filter(s => !this.dataSource.some(n => n.localPk === s.hypervisorPk));
  }

  // Sub-hypervisors whose visors are folded away under their row.
  collapsedSections = new Set<string>(loadCollapsedSections());

  // Array with the properties of the columns that can be used for filtering the data.
  filterProperties: FilterProperties[] = [
    {
      filterName: 'nodes.filter-dialog.online',
      keyNameInElementsArray: 'online',
      type: FilterFieldTypes.Select,
      printableLabelsForValues: [
        {
          value: '',
          label: 'nodes.filter-dialog.online-options.any',
        },
        {
          value: 'true',
          label: 'nodes.filter-dialog.online-options.online',
        },
        {
          value: 'false',
          label: 'nodes.filter-dialog.online-options.offline',
        }
      ],
    },
    {
      filterName: 'nodes.filter-dialog.label',
      keyNameInElementsArray: 'label',
      type: FilterFieldTypes.TextInput,
      maxlength: 100,
    },
    {
      filterName: 'nodes.filter-dialog.key',
      keyNameInElementsArray: 'localPk',
      type: FilterFieldTypes.TextInput,
      maxlength: 66,
    },
    {
      filterName: 'nodes.filter-dialog.dmsg',
      keyNameInElementsArray: 'dmsgServerPk',
      secondaryKeyNameInElementsArray: 'dmsgServerPk_label',
      type: FilterFieldTypes.TextInput,
      maxlength: 66,
    }
  ];

  private authVerificationSubscription: Subscription;
  private dataSubscription!: Subscription;
  private updateTimeSubscription!: Subscription;
  private updateSubscription!: Subscription;
  private navigationsSubscription: Subscription;
  private languageSubscription: Subscription;

  // Vars for keeping track of the data updating.
  secondsSinceLastUpdate = 0;
  private lastUpdate = Date.now();
  updating = false;
  errorsUpdating = false;
  // True if the user manually requested the data to be updated and the update has still
  // not been made.
  lastUpdateRequestedManually = false;

  labeledElementTypes = LabeledElementTypes;

  constructor(
    private nodeService: NodeService,
    private multipleNodeDataService: MultipleNodeDataService,
    private router: Router,
    private dialog: MatDialog,
    private authService: AuthService,
    public storageService: StorageService,
    private ngZone: NgZone,
    private snackbarService: SnackbarService,
    private clipboardService: ClipboardService,
    private translateService: TranslateService,
    private rewardService: RewardService,
    private alertsService: AlertsService,
    route: ActivatedRoute,
    private changeDetectorRef: ChangeDetectorRef,
  ) {
    super();

    // Configure the options menu shown in the top bar.
    this.updateOptionsMenu();

    // Check if logout button must be removed.
    this.authVerificationSubscription = this.authService.checkLogin().subscribe(response => {
      this.canLogOut = response !== AuthStates.AuthDisabled;
      this.updateOptionsMenu();
      this.changeDetectorRef.markForCheck();
    });

    // Show the rewards info if the rewards url was used (also catch old dmsg urls via redirect).
    this.showRewardsInfo = this.router.url.indexOf('rewards') !== -1;
    // Keep showDmsgInfo false — DMSG tab is replaced by Rewards
    this.showDmsgInfo = false;

    // Remove the DMSG filtering options (last entry) since DMSG tab is gone.
    this.filterProperties.splice(this.filterProperties.length - 1);

    // Initialize the data sorter.
    const sortableColumns: SortingColumn[] = [
      this.hypervisorSortData,
      this.stateSortData,
      this.labelSortData,
      this.ipLocationSortData,
      this.transportsCountSortData,
      this.dmsgServerCountSortData,
      this.keySortData,
      this.versionSortData,
      this.configVersionSortData,
      this.servicesCountSortData,
      this.rewardAddressSortData,
    ];
    const listId = this.showRewardsInfo ? 'rl' : this.nodesListId;
    this.dataSorter = new DataSorter(
      this.dialog, this.translateService, this.storageService, sortableColumns, 3, listId
    );
    this.dataSortedSubscription = this.dataSorter.dataSorted.subscribe(() => {
      // When this happens, the data in allNodes has already been sorted.
      this.recalculateElementsToShow();
      this.changeDetectorRef.markForCheck();
    });

    this.dataFilterer = new DataFilterer(
      this.dialog, route, this.router, this.filterProperties, listId
    );
    this.dataFiltererSubscription = this.dataFilterer.dataFiltered.subscribe(data => {
      // Guard: filteredNodes is a Node[] contract relied on by .forEach/.some/.slice
      // below. The very first filter emission (before the initial fetch resolves) or
      // a backend that returns a non-array `data` field (e.g. the wasm hypervisor
      // core mid-boot) would otherwise yield a non-array here and crash the list
      // with "filteredNodes.forEach is not a function".
      this.filteredNodes = Array.isArray(data) ? data : [];

      // The local hypervisor's own visor (the machine serving this UI)
      // must never vanish from its own list. On a cold start it can
      // briefly report offline while it finishes initializing, so an
      // active `online` filter (or a stale filtered/bookmarked URL)
      // would drop it — leaving an empty "no visor matches the filter"
      // list even though the host visor plainly exists. Re-insert it at
      // the top whenever the current filter excluded it.
      if (this.localHypervisorPk && this.allNodes) {
        const localShown = this.filteredNodes.some(n => n.localPk === this.localHypervisorPk);
        if (!localShown) {
          const localNode = this.allNodes.find(n => n.localPk === this.localHypervisorPk);
          if (localNode) {
            this.filteredNodes = [localNode, ...this.filteredNodes];
          }
        }
      }

      // Check if there are offline nodes.
      this.hasOfflineNodes = false;
      this.filteredNodes.forEach(node => {
        if (!node.online) {
          this.hasOfflineNodes = true;
        }
      });

      this.dataSorter.setData(this.filteredNodes);
      this.changeDetectorRef.markForCheck();
    });

    // Get the page requested in the URL.
    this.navigationsSubscription = route.paramMap.subscribe(params => {
      if (params.has('page')) {
        let selectedPage = Number.parseInt(params.get('page')!, 10);
        if (isNaN(selectedPage) || selectedPage < 1) {
          selectedPage = 1;
        }

        this.currentPageInUrl = selectedPage;

        this.recalculateElementsToShow();
      }
      this.changeDetectorRef.markForCheck();
    });

    this.tabsData = homeTabsData();
    this.buildSwitcherTabs();

    // Refresh the data after languaje changes, to ensure the labels used for filtering
    // are updated.
    this.languageSubscription = this.translateService.onLangChange.subscribe(() => {
      this.multipleNodeDataService.forceRefresh();
      this.changeDetectorRef.markForCheck();
    });
  }

  /**
   * Configures the options menu shown in the top bar.
   */
  private updateOptionsMenu() {
    this.options = [];

    this.options.push({
      name: 'nodes.modify-rewards-all',
      actionName: 'modifyRewardsAll',
      icon: 'edit'
    });

    // TODO: remove if the option will not be added again. Delete the translatable strings too.
    /*
    this.options.push({
      name: 'nodes.update-all',
      actionName: 'updateAll',
      icon: 'get_app'
    });
    */
    if (this.canLogOut) {
      this.options.push({
        name: 'common.logout',
        actionName: 'logout',
        icon: 'power_settings_new'
      });
    }
  }

  override ngOnInit() {
    // Restore the user's drag-drop custom order from localStorage so
    // a reload preserves what they explicitly arranged. Empty / parse
    // failure → keep customNodeOrder as the empty default (pure
    // column-sort behavior).
    const savedOrder = this.getLocalValue(this.customNodeOrderKey);
    if (savedOrder && savedOrder.value) {
      try {
        const parsed = JSON.parse(savedOrder.value);
        if (Array.isArray(parsed) && parsed.every(p => typeof p === 'string')) {
          this.customNodeOrder = parsed;
        }
      } catch {
        // Ignore parse failures — leaves customNodeOrder empty.
      }
    }

    // Load the data.
    this.startGettingData(true);

    // Procedure to keep updated the variable that indicates how long ago the data was updated.
    this.ngZone.runOutsideAngular(() => {
      this.updateTimeSubscription =
        timer(5000, 5000).subscribe(() => {
 this.ngZone.run(() => {
          this.secondsSinceLastUpdate = Math.floor((Date.now() - this.lastUpdate) / 1000);
        }); this.changeDetectorRef.markForCheck(); 
});
    });

    return super.ngOnInit();
  }

  ngOnDestroy() {
    this.authVerificationSubscription.unsubscribe();
    this.dataSubscription.unsubscribe();
    this.updateTimeSubscription.unsubscribe();
    this.navigationsSubscription.unsubscribe();
    this.languageSubscription.unsubscribe();

    if (this.updateSubscription) {
      this.updateSubscription.unsubscribe();
    }

    this.dataSortedSubscription.unsubscribe();
    this.dataSorter.dispose();

    this.dataFiltererSubscription.unsubscribe();
    this.dataFilterer.dispose();
  }

  /**
   * Called when an option form the top bar is selected.
   * @param actionName Name of the selected option, as defined in the this.options array.
   */
  performAction(actionName: string | null) {
    if (actionName === 'logout') {
      this.logout();
    } else if (actionName === 'updateAll') {
      this.updateAll();
    } else if (actionName === 'modifyRewardsAll') {
      this.changeRewardsToAll();
    }
  }

  /**
   * Builds the visor-switcher chips (one per visor in the list) shown in the top
   * bar. Same shape/icons as the node page's switcher so the row is consistent
   * across the list and detail pages; clicking a chip opens that visor's info
   * page. Best-effort: leaves the row empty until node data is available.
   */
  private buildSwitcherTabs() {
    this.switcherTabs = visorSwitcherChips(this.allNodes || []);
  }

  /**
   * Returns the scss class to be used to show the current status of the node.
   * @param forDot If true, returns a class for creating a colored dot. If false,
   * returns a class for a colored text.
   */
  nodeStatusClass(node: Node, forDot: boolean): string {
    if (node.online) {
      if (node.health && node.health.servicesHealth === KnownHealthStatuses.Unhealthy) {
        return forDot ? 'dot-yellow blinking' : 'yellow-text';
      } else if (node.health && node.health.servicesHealth === KnownHealthStatuses.Healthy) {
        return forDot ? 'dot-green' : 'green-text';
      } else {
        return forDot ? 'dot-outline-gray' : '';
      }
    } else if (node.linkState === 'reconnecting' || node.linkState === 'restarting') {
      return forDot ? 'dot-yellow' : 'yellow-text';
    } else if (node.linkState === 'detached') {
      return forDot ? 'dot-outline-gray' : '';
    } else if (node.isStale) {
      // Offline but the row carries last-known data from the
      // hypervisor's summary cache. Distinguish from plain offline.
      return forDot ? 'dot-red dimmed' : 'red-text dimmed';
    } else {
      return forDot ? 'dot-red' : 'red-text';
    }
  }

  /**
   * Returns the text to be used to indicate the current status of the node.
   * @param forTooltip If true, returns a text for a tooltip. If false, returns a
   * text for the node list shown on small screens.
   */
  nodeStatusText(node: Node, forTooltip: boolean): string {
    if (node.online) {
      if (node.health && node.health.servicesHealth === KnownHealthStatuses.Healthy) {
        return 'node.statuses.online' + (forTooltip ? '-tooltip' : '');
      } else if (node.health && node.health.servicesHealth === KnownHealthStatuses.Unhealthy) {
        return 'node.statuses.partially-online' + (forTooltip ? '-tooltip' : '');
      } else if (node.health && node.health.servicesHealth === KnownHealthStatuses.Connecting) {
        return 'node.statuses.connecting' + (forTooltip ? '-tooltip' : '');
      } else {
        return 'node.statuses.unknown' + (forTooltip ? '-tooltip' : '');
      }
    } else if (node.linkState === 'reconnecting' || node.linkState === 'restarting' || node.linkState === 'detached') {
      return 'node.statuses.' + node.linkState + (forTooltip ? '-tooltip' : '');
    } else if (node.isStale) {
      return 'node.statuses.stale' + (forTooltip ? '-tooltip' : '');
    } else {
      return 'node.statuses.offline' + (forTooltip ? '-tooltip' : '');
    }
  }

  /**
   * Returns "last seen Xm ago" for a stale-cached row, or empty for
   * fresh / never-seen rows. Used as a small caption beside the row's
   * label so the operator knows how old the displayed data is.
   */
  lastSeenText(node: Node): string {
    if (!node.lastSeenAt) {
      return '';
    }
    const seen = new Date(node.lastSeenAt).getTime();
    if (isNaN(seen)) {
      return '';
    }
    const diffMs = Date.now() - seen;
    if (diffMs < 0) {
      return '';
    }
    const sec = Math.floor(diffMs / 1000);
    if (sec < 60) {
      return `last seen ${sec}s ago`;
    }
    const min = Math.floor(sec / 60);
    if (min < 60) {
      return `last seen ${min}m ago`;
    }
    const hr = Math.floor(min / 60);
    if (hr < 24) {
      return `last seen ${hr}h ago`;
    }
    const day = Math.floor(hr / 24);

    return `last seen ${day}d ago`;
  }

  /**
   * Makes the node list to be immediately refreshed.
   * @param requestedManually True if the data is going to be loaded because of a direct request
   * from the user.
   */
  forceDataRefresh(requestedManually = false) {
    if (requestedManually) {
      this.lastUpdateRequestedManually = true;
    }

    this.multipleNodeDataService.forceRefresh();
  }

  /**
   * Starts getting the data from the backend.
   */
  private startGettingData(checkSavedData: boolean) {
    // Use saved data or get from the server. If there is no saved data, savedData is null.
    const savedData = checkSavedData ? this.getLocalValue(this.persistentServerDataResponseKey) : null;
    let nextOperation: Observable<any> = this.multipleNodeDataService.startRequestingData();
    if (savedData) {
      nextOperation = of(JSON.parse(savedData.value));
    }

    // Get the node list.
    this.dataSubscription = nextOperation.subscribe((result: MultipleNodesBackendData) => {        
      if (!savedData) {
        this.saveLocalValue(this.persistentServerDataResponseKey, JSON.stringify(result));
      }

      this.updating = result ? result.updating : true;

      if (result && !result.updating) {
        // If the data was obtained.
        if (result.data && !result.error) {
          // Tree shape from #2633's /api/visors-tree-summary. Populate
          // `sections` + the local hypervisor PK BEFORE filtering, so the
          // filter pass (in the dataFiltered subscription) can guarantee
          // the local visor is always shown. Header shows the local
          // hypervisor PK; if the response is empty (older backend, or
          // pre-init) the header falls back to blank.
          if (result.sections && result.sections.length > 0) {
            this.sections = result.sections;
            this.localHypervisorPk = result.sections[0].hypervisorPk;
          } else {
            this.sections = [];
            this.localHypervisorPk = '';
          }

          // Never store a non-array in allNodes: a malformed/error summary body
          // would otherwise break the data filterer + the switcher (see
          // visorSwitcherChips). Fall back to empty so the UI renders instead of
          // hanging when the fleet is mid-churn (visors restarting/reconfiguring).
          this.allNodes = Array.isArray(result.data) ? (result.data as Node[]) : [];
          this.dataFilterer.setData(this.allNodes);
          this.buildSwitcherTabs();

          // Fetch reward data if on the rewards tab and not yet loaded
          if (this.showRewardsInfo && !this.rewardDataLoaded && !this.rewardDataLoading) {
            this.loadRewardData();
          }

          this.loading = false;
          // Close any previous temporary loading error msg.
          this.snackbarService.closeCurrentIfTemporaryError();

          this.lastUpdate = result.momentOfLastCorrectUpdate;
          this.secondsSinceLastUpdate = Math.floor((Date.now() - result.momentOfLastCorrectUpdate) / 1000);
          this.errorsUpdating = false;
          AppComponent.currentInstance.hideDataProblemMsg();

          if (this.lastUpdateRequestedManually) {
            // Show a confirmation msg.
            this.snackbarService.showDone('common.refreshed', null);
            this.lastUpdateRequestedManually = false;
          }

        // If there was an error while obtaining the data.
        } else if (result.error) {
          // Show an error msg if it has not be done before during the current attempt to obtain the data.
          if (!this.errorsUpdating) {
            if (this.loading) {
              this.snackbarService.showError('common.loading-error', null, true, result.error);
            } else {
              this.snackbarService.showError('nodes.error-load', null, true, result.error);
            }
          }

          // Stop the loading indicator and show a warning icon.
          this.loading = false;
          this.errorsUpdating = true;
          AppComponent.currentInstance.showDataProblemMsg();
        }
      }

      // If old saved data was used, repeat the operation, ignoring the saved data.
      if (savedData) {
        this.startGettingData(false);
      }
      this.changeDetectorRef.markForCheck();
    });
  }

  /**
   * Recalculates which elements should be shown on the UI.
   */
  private recalculateElementsToShow() {
    // Needed to prevent racing conditions.
    this.currentPage = this.currentPageInUrl;

    // Needed to prevent racing conditions.
    if (this.filteredNodes) {
      // Annotate before pagination so the sort columns referencing
      // transportsCount / servicesCount have values to sort by.
      // Annotation is per-node and idempotent — safe to re-run on
      // every refresh.
      this.filteredNodes.forEach(n => this.annotateForSort(n));

      // If the user has dragged rows into a custom order, apply that
      // ordering first (over the column-sorter's output). Rows not in
      // the saved order keep the sorter's relative order, appended
      // after the explicit rows. Empty customNodeOrder = pure column
      // sort (the historical behavior).
      if (this.customNodeOrder.length > 0) {
        this.filteredNodes = this.applyCustomOrder(this.filteredNodes);
      }

      // The search box and the quick filter chips narrow the list further.
      const everyNode = this.filteredNodes.concat(...this.subSections.map(s => s.nodes || []));
      this.newestVersion = everyNode.reduce<number[] | null>((best, n) => {
        const v = versionParts(n.version);

        return v && (!best || compareVersions(v, best) > 0) ? v : best;
      }, null);
      this.appNames = fleetAppNames(everyNode);
      const visible = this.filteredNodes.filter(n => this.matchesQuickFilter(n));
      this.quickFilterHides = this.filteredNodes.length - visible.length;

      // Calculate the pagination values.
      const maxElements = AppConfig.maxFullListElements;
      this.numberOfPages = Math.ceil(visible.length / maxElements);
      if (this.currentPage > this.numberOfPages) {
        this.currentPage = this.numberOfPages;
      }

      // Limit the elements to show.
      const start = maxElements * (this.currentPage - 1);
      const end = start + maxElements;
      this.nodesToShow = visible.slice(start, end);
    } else {
      this.nodesToShow = null;
    }

    if (this.nodesToShow) {
      this.dataSource = this.nodesToShow;
    }
  }

  /** Whether the visor runs an older version than the newest one in the list. */
  isOutdated(node: Node): boolean {
    const v = versionParts(node.version);

    return !!v && !!this.newestVersion && compareVersions(v, this.newestVersion) < 0;
  }

  private matchesQuickFilter(node: Node): boolean {
    switch (this.quickChip) {
      case 'online':
        if (!node.online) {
          return false;
        }
        break;
      case 'offline':
        if (node.online) {
          return false;
        }
        break;
      case 'outdated':
        if (!this.isOutdated(node)) {
          return false;
        }
        break;
      case 'no-reward':
        if (node.rewardsAddress) {
          return false;
        }
        break;
    }
    if (this.appFilter && !runsApp(node, this.appFilter)) {
      return false;
    }
    const q = this.quickSearch.trim().toLowerCase();
    if (!q) {
      return true;
    }

    return [node.label, node.localPk, node.ip, node.publicIp, node.cityName, node.regionName, node.countryCode, node.version]
      .some(s => !!s && s.toLowerCase().includes(q));
  }

  /** A sub-hypervisor section's visors that pass the search box and chip. */
  quickFiltered(nodes: Node[] | undefined): Node[] {
    return (nodes || []).filter(n => this.matchesQuickFilter(n));
  }

  /** Whether a row is the hypervisor serving this UI, which keeps the gold star. */
  isLocalHypervisor(node: Node): boolean {
    return this.localHypervisorPk ? node.localPk === this.localHypervisorPk : !!node.isHypervisor;
  }

  /** The sub-section a row's visor runs as hypervisor, if any. */
  sectionOf(pk: string): NodeSection | undefined {
    return this.subSections.find(s => s.hypervisorPk === pk);
  }

  /** A sub-hypervisor's visors for nesting under its row, without its own row. */
  childNodes(section: NodeSection): Node[] {
    return this.quickFiltered(section.nodes).filter(n => n.localPk !== section.hypervisorPk);
  }

  toggleSection(pk: string) {
    if (!this.collapsedSections.delete(pk)) {
      this.collapsedSections.add(pk);
    }
    try {
      localStorage.setItem(collapsedSectionsKey, JSON.stringify([...this.collapsedSections]));
    } catch {
      // The choice then lasts only for this page view.
    }
  }

  setQuickSearch(text: string) {
    this.quickSearch = text;
    this.recalculateElementsToShow();
    this.changeDetectorRef.markForCheck();
  }

  setQuickChip(chip: NodeListComponent['quickChip']) {
    this.quickChip = this.quickChip === chip ? 'all' : chip;
    this.recalculateElementsToShow();
    this.changeDetectorRef.markForCheck();
  }

  toggleCompact() {
    this.compact = !this.compact;
    try {
      localStorage.setItem(compactKey, String(this.compact));
    } catch {
      // The choice then lasts only for this page view.
    }
  }

  setAppFilter(name: string) {
    this.appFilter = name;
    this.recalculateElementsToShow();
    this.changeDetectorRef.markForCheck();
  }

  toggleApps() {
    this.showApps = !this.showApps;
    try {
      localStorage.setItem(appsColumnKey, String(this.showApps));
    } catch {
      // The choice then lasts only for this page view.
    }
  }

  nodeAppChips(node: Node): AppChip[] {
    return appChips(node);
  }

  /** The per-type transport counts as one line each, for the compact row's tooltip. */
  transportBreakdown(node: Node): string {
    return this.getTransportCounts(node)
      .map(e => `${e.type} ${e.count} (${e.incoming}↓ ${e.outgoing}↑)`).join('\n');
  }

  toggleSelected(node: Node) {
    if (this.selected.has(node.localPk)) {
      this.selected.delete(node.localPk);
    } else {
      this.selected.add(node.localPk);
    }
  }

  /** Ticks every visor on this page, or clears them all when all are already ticked. */
  toggleSelectPage() {
    const page = this.dataSource || [];
    if (page.length > 0 && page.every(n => this.selected.has(n.localPk))) {
      page.forEach(n => this.selected.delete(n.localPk));
    } else {
      page.forEach(n => this.selected.add(n.localPk));
    }
  }

  get pageAllSelected(): boolean {
    const page = this.dataSource || [];

    return page.length > 0 && page.every(n => this.selected.has(n.localPk));
  }

  clearSelection() {
    this.selected.clear();
  }

  /** The ticked visors that are still in the list, sub-hypervisor sections included. */
  private selectedNodes(): Node[] {
    const seen = new Set<string>();

    return (this.allNodes || []).concat(...this.subSections.map(s => s.nodes || [])).filter(n => {
      if (!this.selected.has(n.localPk) || seen.has(n.localPk)) {
        return false;
      }
      seen.add(n.localPk);

      return true;
    });
  }

  /** Opens the dialog that adds, starts or stops an app on each ticked visor. */
  appActionSelected(mode: BulkAppMode) {
    const direct = new Set((this.allNodes || []).map(n => n.localPk));
    const nodes: BulkAppNode[] = this.selectedNodes().map(n => {
      return {
        key: n.localPk,
        label: n.label,
        online: !!n.online,
        viaSubHypervisor: !direct.has(n.localPk),
        apps: (n.apps || []).map(a => a.name),
      };
    });
    BulkAppActionComponent.openDialog(this.dialog, { mode: mode, nodes: nodes }).afterClosed().subscribe(changed => {
      if (changed) {
        this.multipleNodeDataService.forceRefresh();
      }
      this.changeDetectorRef.markForCheck();
    });
  }

  updateSelected() {
    this.updateAll(this.selectedNodes());
  }

  rewardsSelected() {
    this.changeRewardsToAll(this.selectedNodes());
  }

  /** Asks each ticked online visor to restart, after a confirmation. */
  restartSelected() {
    const nodes = this.selectedNodes().filter(n => n.online);
    if (nodes.length === 0) {
      this.snackbarService.showError('nodes.bulk.none-online');

      return;
    }
    const confirmationDialog = GeneralUtils.createConfirmationDialog(
      this.dialog, this.translateService.instant('nodes.bulk.restart-confirmation', { n: nodes.length }),
    );
    confirmationDialog.componentInstance.operationAccepted.subscribe(() => {
      confirmationDialog.close();
      nodes.forEach(n => this.nodeService.restart(n.localPk).subscribe({
        next: () => {
          this.snackbarService.showDone(this.translateService.instant('nodes.bulk.restarting', { name: n.label }));
          this.changeDetectorRef.markForCheck();
        },
        error: () => {
          this.snackbarService.showError(this.translateService.instant('nodes.bulk.restart-error', { name: n.label }));
          this.changeDetectorRef.markForCheck();
        },
      }));
      this.changeDetectorRef.markForCheck();
    });
  }

  /**
   * Pre-computes the numeric counts the new column sorters need
   * (transports + services). Mutates the node in place. Safe to
   * re-run on each refresh — the values come from already-loaded
   * node fields, no extra API calls.
   */
  private annotateForSort(node: Node): void {
    node.transportsCount = node.transports ? node.transports.length : 0;
    node.servicesCount = this.getNodeServices(node).length;
    node.dmsgServerCount = this.getDmsgServerCount(node);
  }

  /**
   * Total count of dmsg servers this visor is connected to. Prefers the
   * rich dmsgServers list (per-server pk + carrier), falls back to the
   * legacy connectedDmsgServers array, then to a single server if only a
   * primary dmsgServerPk is known. Used both by the sort column and as
   * the "Total" line in the DMSG cell.
   */
  getDmsgServerCount(node: Node): number {
    if (node.dmsgServers && node.dmsgServers.length > 0) {
      return node.dmsgServers.length;
    }
    if (node.connectedDmsgServers && node.connectedDmsgServers.length > 0) {
      return node.connectedDmsgServers.length;
    }

    return node.dmsgServerPk ? 1 : 0;
  }

  /**
   * Maps a dmsg server's transport protocol (as reported by the visor:
   * tcp | ws | wss | webtransport | quic | skynet) to the short carrier label
   * shown in the DMSG cell, mirroring how the Transports cell shows a
   * short uppercase type. Unknown/blank protocols fall back to "?".
   */
  private dmsgCarrierLabel(protocol: string | undefined): string {
    switch ((protocol || '').toLowerCase()) {
      case 'wss': return 'WSS';
      case 'ws': return 'WS';
      case 'webtransport': return 'WT';
      case 'tcp': return 'TCP';
      case 'quic': return 'QUIC';
      case 'skynet': return 'SKY';
      default: return '?';
    }
  }

  /**
   * Returns per-carrier counts of the dmsg servers a node is connected to
   * ({type, count}), so the DMSG cell breaks its total down by carrier the
   * same way the Transports cell breaks its total down by transport type.
   * Only available when the rich dmsgServers list carries per-server
   * protocols; empty otherwise (the cell then shows just the total).
   */
  getDmsgCounts(node: Node): {type: string, count: number}[] {
    if (!node.dmsgServers || node.dmsgServers.length === 0) {
      return [];
    }
    const counts: {[key: string]: number} = {};
    node.dmsgServers.forEach(s => {
      const carrier = this.dmsgCarrierLabel(s.protocol);
      counts[carrier] = (counts[carrier] || 0) + 1;
    });

    return Object.keys(counts).sort().map(k => {
      return { type: k, count: counts[k] };
    });
  }

  /**
   * Reorders `nodes` so any PK present in customNodeOrder comes
   * first (in the saved order), followed by everything else in its
   * existing (column-sorter-imposed) order. Doesn't allocate when
   * customNodeOrder is empty.
   */
  private applyCustomOrder(nodes: Node[]): Node[] {
    if (this.customNodeOrder.length === 0) {
      return nodes;
    }
    const byPk = new Map<string, Node>();
    nodes.forEach(n => byPk.set(n.localPk, n));
    const ordered: Node[] = [];
    const seen = new Set<string>();
    for (const pk of this.customNodeOrder) {
      const n = byPk.get(pk);
      if (n) {
        ordered.push(n);
        seen.add(pk);
      }
    }
    nodes.forEach(n => {
      if (!seen.has(n.localPk)) {
        ordered.push(n);
      }
    });

    return ordered;
  }

  /**
   * cdkDropList drop handler. Reorders the visible page in place and
   * persists the resulting PK order to localStorage. The whole-list
   * order (across pagination) is reconstructed by capturing the
   * current filteredNodes PK order with the drop applied; rows on
   * other pages keep their existing slot.
   */
  rowDropped(event: CdkDragDrop<Node[]>): void {
    if (!this.nodesToShow || event.previousIndex === event.currentIndex) {
      return;
    }
    // Move within the visible page first so the UI updates without
    // waiting for a full refresh cycle.
    moveItemInArray(this.nodesToShow, event.previousIndex, event.currentIndex);
    this.dataSource = this.nodesToShow;

    // Reconstruct full filteredNodes order: keep the page's new
    // arrangement and merge with the other pages' rows in their
    // original order.
    const pageSize = AppConfig.maxFullListElements;
    const start = pageSize * (this.currentPage - 1);
    const newFiltered = this.filteredNodes.slice();
    for (let i = 0; i < this.nodesToShow.length; i++) {
      newFiltered[start + i] = this.nodesToShow[i];
    }
    this.filteredNodes = newFiltered;

    // Persist the entire filtered order as the custom order.
    this.customNodeOrder = newFiltered.map(n => n.localPk);
    this.saveLocalValue(this.customNodeOrderKey, JSON.stringify(this.customNodeOrder));
  }

  /**
   * Clears the user's drag-drop custom order. Triggered by the
   * column-sort headers (which would otherwise be ignored for any
   * rows the user manually arranged). Without this, clicking a
   * column header on a list where the user had dragged rows would
   * leave the rows stuck where they were, surprising operators
   * who expected a sort to fully take effect.
   */
  resetCustomOrder(): void {
    if (this.customNodeOrder.length === 0) {
      return;
    }
    this.customNodeOrder = [];
    this.saveLocalValue(this.customNodeOrderKey, '');
  }

  /**
   * Wrapper around dataSorter.changeSortingOrder that also clears
   * any active custom drag-drop order, then re-paginates so the
   * fresh sort takes effect immediately. Used by the column header
   * (click) handlers in node-list.component.html so a column sort
   * always wins over a previously-set custom order.
   */
  changeSort(column: SortingColumn): void {
    this.resetCustomOrder();
    this.dataSorter.changeSortingOrder(column);
  }

  logout() {
    const confirmationDialog = GeneralUtils.createConfirmationDialog(this.dialog, 'common.logout-confirmation');

    confirmationDialog.componentInstance.operationAccepted.subscribe(() => {
      confirmationDialog.componentInstance.closeModal();

      this.authService.logout().subscribe(
        () => {
 this.router.navigate(['login']); this.changeDetectorRef.markForCheck(); 
},
        () => {
 this.snackbarService.showError('common.logout-error'); this.changeDetectorRef.markForCheck(); 
}
      );
      this.changeDetectorRef.markForCheck();
    });
  }

  // Updates all visors.
  updateAll(nodes: Node[] = this.dataSource) {
    if (!nodes || nodes.length === 0) {
      this.snackbarService.showError('nodes.no-visors-to-update');

      return;
    }

    const updatableNodes: NodeData[] = [];
    const nonUpdatableNodes: NodeData[] = [];
    nodes.forEach(node => {
      if (node.online) {
        const nodeData: NodeData = {
          key: node.localPk,
          label: node.label,
          version: node.version,
          tag: node.buildTag,
        };

        if (GeneralUtils.checkIfTagIsUpdatable(node.buildTag)) {
          updatableNodes.push(nodeData);
        } else {
          nonUpdatableNodes.push(nodeData);
        }
      }
    });

    UpdateAllComponent.openDialog(this.dialog, updatableNodes, nonUpdatableNodes);
  }

  // Opens the modal window for changing the rewards address of all online nodes.
  changeRewardsToAll(nodes: Node[] = this.dataSource) {
    if (!nodes || nodes.length === 0) {
      this.snackbarService.showError('nodes.no-visors-to-modify');

      return;
    }

    const nodesToModify: NodeToEditData[] = [];
    nodes.forEach(node => {
      if (node.online) {
        const nodeData: NodeToEditData = {
          key: node.localPk,
          label: node.label,
        };
        nodesToModify.push(nodeData);
      }
    });

    const params: BulkRewardAddressParams = { nodes: nodesToModify };

    BulkRewardAddressChangerComponent.openDialog(this.dialog, params);
  }

  /**
   * Recursively updates the visors in the list. It returns how many visors the function was not
   * able to update.
   * @param keys Keys of the visors to update. The list will be altered by the function.
   * @param labels Labels of the visors to update. The list will be altered by the function.
   * @param errors Errors found during the process. For internal use.
   */
  private recursivelyUpdateWallets(keys: string[], labels: string[], errors = 0): Observable<number> {
    /* eslint-disable arrow-body-style */
    return this.nodeService.update(keys[keys.length - 1]).pipe(catchError(() => {
      // If there is a problem updating a visor, return null to be able to continue with
      // the process.
      return of(null);
    }), mergeMap(response => {
      // Show the result of the current step.
      if (response && response.updated && !response.error) {
        this.snackbarService.showDone(this.translateService.instant('nodes.update.done', { name: labels[labels.length - 1] }));
      } else {
        this.snackbarService.showError(this.translateService.instant('nodes.update.update-error', { name: labels[labels.length - 1] }));
        errors += 1;
      }

      keys.pop();
      labels.pop();

      // Go to the next step.
      if (keys.length >= 1) {
        return this.recursivelyUpdateWallets(keys, labels, errors);
      }

      return of(errors);
    }));
  }

  /**
   * Opens the modal window used on small screens with the options of an element.
   */
  showOptionsDialog(node: Node) {
    const options: SelectableOption[] = [
      {
        icon: 'filter_none',
        label: 'nodes.copy-key',
      }
    ];

    options.push({
      icon: 'short_text',
      label: 'labeled-element.edit-label',
    });

    if (!node.online) {
      options.push({
        icon: 'close',
        label: 'nodes.delete-node',
      });
    }

    SelectOptionComponent.openDialog(this.dialog, options, 'common.options').afterClosed().subscribe((selectedOption: number) => {
      if (selectedOption === 1) {
        this.copySpecificTextToClipboard(node.localPk);
      } else if (selectedOption === 2) {
        this.showEditLabelDialog(node);
      } else if (selectedOption === 3) {
        this.deleteNode(node);
      }
      this.changeDetectorRef.markForCheck();
    });
  }

  /**
   * Copies the public key of a visor to the clipboard.
   */
  copyToClipboard(node: Node) {
    this.copySpecificTextToClipboard(node.localPk);
  }

  /**
   * Copies a text to the clipboard.
   * @param text Text to copy.
   */
  private copySpecificTextToClipboard(text: string) {
    if (this.clipboardService.copy(text)) {
      this.snackbarService.showDone('copy.copied');
    }
  }

  /**
   * Opens the modal window for changing the label of a node.
   */
  showEditLabelDialog(node: Node) {
    let labelInfo =  this.storageService.getLabelInfo(node.localPk);
    if (!labelInfo) {
      labelInfo = {
        id: node.localPk,
        label: '',
        identifiedElementType: LabeledElementTypes.Node,
      };
    }

    EditLabelComponent.openDialog(this.dialog, labelInfo).afterClosed().subscribe((changed: boolean) => {
      if (changed) {
        this.forceDataRefresh();
      }
      this.changeDetectorRef.markForCheck();
    });
  }

  /**
   * Removes an offline node from the list, until seeing it online again.
   */
  deleteNode(node: Node) {
    const confirmationDialog = GeneralUtils.createConfirmationDialog(this.dialog, 'nodes.delete-node-confirmation');

    confirmationDialog.componentInstance.operationAccepted.subscribe(() => {
      confirmationDialog.close();
      this.storageService.setLocalNodesAsHidden([node.localPk], [node.ip]);
      this.forgetOnHypervisor([node.localPk]);
      this.forceDataRefresh();
      this.snackbarService.showDone('nodes.deleted');
      this.changeDetectorRef.markForCheck();
    });
  }

  /**
   * Returns an array of {type, count, incoming, outgoing} entries for
   * transport types on the given node. Direction is from the node's
   * perspective: outgoing = this visor dialed it (transport.initiator),
   * incoming = it accepted an inbound dial. Types are displayed uppercase.
   */
  getTransportCounts(node: Node): {type: string, count: number, incoming: number, outgoing: number}[] {
    if (!node.transports || node.transports.length === 0) {
      return [];
    }
    const counts: {[key: string]: {count: number, incoming: number, outgoing: number}} = {};
    node.transports.forEach(t => {
      const tp = (t.type || 'unknown').toUpperCase();
      // Skip the "?" placeholder type emitted by sub-hypervisors that
      // predate the TransportSummaries field (#2789) — they only send
      // the count and the backend synthesizes typeless placeholders to
      // keep node.transports.length right. Including "?" as a per-type
      // row clutters the cell ("?: 35"). The template still renders
      // the Total line from node.transports.length so the operator
      // sees the count.
      if (tp === '?') {
        return;
      }
      if (!counts[tp]) {
        counts[tp] = {count: 0, incoming: 0, outgoing: 0};
      }
      counts[tp].count++;
      if (t.initiator) {
        counts[tp].outgoing++;
      } else {
        counts[tp].incoming++;
      }
    });

    return Object.keys(counts).sort().map(k => ({
      type: k, count: counts[k].count, incoming: counts[k].incoming, outgoing: counts[k].outgoing,
    }));
  }

  /**
   * Returns the total incoming/outgoing transport counts for a node,
   * summed across all (non-placeholder) types. Used for the Total line
   * in the Transports column.
   */
  getTransportTotals(node: Node): {incoming: number, outgoing: number} {
    let incoming = 0;
    let outgoing = 0;
    if (node.transports) {
      node.transports.forEach(t => {
        if ((t.type || '').toUpperCase() === '?') {
          return;
        }
        if (t.initiator) {
          outgoing++;
        } else {
          incoming++;
        }
      });
    }

    return {incoming: incoming, outgoing: outgoing};
  }

  /**
   * Returns an array of service display names active on the given node.
   */
  getNodeServices(node: Node): string[] {
    const services: string[] = [];
    if (node.apps) {
      node.apps.forEach(app => {
        if (app.status === 1) {
          if (app.name === 'skysocks') {
            services.push('Proxy Server');
          } else if (app.name === 'vpn-server') {
            services.push('VPN Server');
          }
        }
      });
    }
    if (node.isPublic) {
      services.push('Public Visor');
    }
    if (node.autoconnectTransports) {
      services.push('Autoconnect');
    }

    return services;
  }

  /**
   * Loads reward data for all known visors.
   */
  private loadRewardData(): void {
    if (!this.allNodes || this.allNodes.length === 0) {
      return;
    }

    this.rewardDataLoading = true;
    // The visors nested under a sub-hypervisor have rows on the rewards view too.
    const pks = [...new Set(this.allNodes.concat(...this.subSections.map(s => s.nodes || [])).map(n => n.localPk))];

    this.rewardService.fetchRewardData(pks).subscribe(dataMap => {
      this.rewardDataMap = dataMap;
      this.rewardDates = this.rewardService.getCachedDates();
      this.rewardDateHeaders = this.rewardDates.map(d => this.rewardService.formatDateShort(d));
      this.rewardDataLoading = false;
      this.rewardDataLoaded = true;
      this.changeDetectorRef.markForCheck();
    });
  }

  /**
   * Returns the reward data for a given visor PK, or null if not available.
   */
  getRewardData(pk: string): VisorRewardData | null {
    return this.rewardDataMap.get(pk) || null;
  }

  /**
   * Returns the reward amount for a visor on a given date, formatted for display.
   */
  getRewardAmount(pk: string, date: string): string {
    const data = this.rewardDataMap.get(pk);
    if (!data || !data.dailyAmounts[date] || data.dailyAmounts[date] === 0) {
      return '-';
    }

    return data.dailyAmounts[date].toFixed(2);
  }

  /**
   * Returns the CSS class for a reward cell based on sent status.
   */
  getRewardClass(pk: string, date: string): string {
    const data = this.rewardDataMap.get(pk);
    if (!data || !data.dailyAmounts[date] || data.dailyAmounts[date] === 0) {
      return '';
    }

    return data.dailySent[date] ? 'reward-sent' : 'reward-pending';
  }

  /**
   * Returns the week total for a visor, formatted for display.
   */
  getWeekTotal(pk: string): string {
    const data = this.rewardDataMap.get(pk);
    if (!data || data.weekTotal === 0) {
      return '-';
    }

    return data.weekTotal.toFixed(2);
  }

  /**
   * Returns the reward address for a visor, or "-" if not set.
   */
  getRewardAddress(pk: string): string {
    // First check the node's own rewardsAddress field
    const node = this.allNodes?.find(n => n.localPk === pk) ||
      this.subSections.map(s => (s.nodes || []).find(n => n.localPk === pk)).find(n => !!n);
    if (node?.rewardsAddress) {
      return node.rewardsAddress;
    }
    // Fall back to reward service data
    const data = this.rewardDataMap.get(pk);
    if (data?.rewardAddress) {
      return data.rewardAddress;
    }

    return '-';
  }

  /**
   * Also drops the visors from the hypervisor's remembered list, so they stay
   * gone after it restarts. A visor that is connected again is refused there.
   */
  private forgetOnHypervisor(pks: string[]) {
    pks.forEach(pk => this.alertsService.forget(pk).subscribe({ error: () => {} }));
  }

  /**
   * Removes all offline nodes from the list, until seeing them online again.
   */
  removeOffline() {
    let confirmationText = 'nodes.delete-all-offline-confirmation';
    if (this.dataFilterer.currentFiltersTexts && this.dataFilterer.currentFiltersTexts.length > 0) {
      confirmationText = 'nodes.delete-all-filtered-offline-confirmation';
    }

    const confirmationDialog = GeneralUtils.createConfirmationDialog(this.dialog, confirmationText);

    confirmationDialog.componentInstance.operationAccepted.subscribe(() => {
      confirmationDialog.close();

      // Prepare all offline nodes to be removed.
      const nodesToRemove: string[] = [];
      const ipsToRemove: (string | null)[] = [];
      this.filteredNodes.forEach(node => {
        if (!node.online) {
          nodesToRemove.push(node.localPk);
          ipsToRemove.push(node.ip);
        }
      });

      // Remove the nodes and show the result.
      if (nodesToRemove.length > 0) {
        this.storageService.setLocalNodesAsHidden(nodesToRemove, ipsToRemove);
        this.forgetOnHypervisor(nodesToRemove);

        this.forceDataRefresh();

        if (nodesToRemove.length === 1) {
          this.snackbarService.showDone('nodes.deleted-singular');
        } else {
          this.snackbarService.showDone('nodes.deleted-plural', { number: nodesToRemove.length });
        }
      }
      this.changeDetectorRef.markForCheck();
    });
  }
}
