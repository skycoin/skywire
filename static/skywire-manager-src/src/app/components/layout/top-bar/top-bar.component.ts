import { Component, Input, Output, EventEmitter, OnInit, OnDestroy, ChangeDetectionStrategy, ChangeDetectorRef, ElementRef, ViewChild } from '@angular/core';
import { Subscription, delay, of } from 'rxjs';
import { MatDialog } from '@angular/material/dialog';
import { Router } from '@angular/router';

import { LanguageService, LanguageData } from 'src/app/services/language.service';
import { SelectableOption, SelectOptionComponent } from '../select-option/select-option.component';
import { SelectLanguageComponent } from '../select-language/select-language.component';
import { AppState, VpnClientService } from 'src/app/services/vpn-client.service';
import { VpnHelpers } from '../../vpn/vpn-helpers';
import { DataUnits, VpnSavedDataService } from 'src/app/services/vpn-saved-data.service';
import { AppModeService } from 'src/app/services/app-mode.service';
import { StorageService } from 'src/app/services/storage.service';
import { CommandPaletteService, paletteIsMac } from 'src/app/services/command-palette.service';

/**
 * Properties of a tab shown in TopBarComponent.
 */
export interface TabButtonData {
  /**
   * Array with the parts of the route that must be openned by the tab. This array must the
   * same that would be usend in the "routerLink" property of an <a> tag.
   */
  linkParts: string[] | null;
  icon: string;
  label: string;
  /**
   * Optional second line rendered under the label (visor-switcher chips use it for
   * the public-ip / lan-ip line). Plain text, not a translation key.
   */
  sublabel?: string;
  /**
   * If true, the button is not visible in the "lg" window size and larger.
   */
  onlyIfLessThanLg?: boolean;
  /**
   * If set, clicking the tab opens this URL in a new window instead of navigating via the router.
   */
  externalUrl?: string;
  /**
   * Optional grouping marker. The home top-bar uses 'local' vs
   * 'network' to separate tabs that summarize the hypervisor's own
   * visors from tabs that summarize the wider deployment.
   * Consecutive tabs with the same group render as a cluster; a
   * change in group inserts a visual separator in the tab strip.
   */
  group?: string;
  /**
   * When true, the tab is omitted from the rendered strip (both the home-nav
   * row and the page-tabs row). Used to hide tabs that have no backing in the
   * current mode — e.g. Rewards / Resources on a browser wasm hypervisor —
   * without removing the entry, so the array indices (and each page's fixed
   * selectedTabIndex) stay stable.
   */
  hidden?: boolean;
  /**
   * When true, the tab moves into the strip's "More" menu while the strip does
   * not fit on one row.
   */
  collapsible?: boolean;
}

/**
 * Watches a strip of tabs and reports when it no longer fits on one row. The
 * width the full strip needs is measured while it is expanded and kept while
 * collapsed, when those tabs are not rendered.
 */
class TabStripFit {
  collapsed = false;
  private observer?: ResizeObserver;
  private strip?: HTMLElement;
  private widthNeeded = 0;

  constructor(private changed: () => void) { }

  watch(strip: HTMLElement | undefined) {
    if (strip === this.strip) {
      return;
    }
    this.stop();
    this.strip = strip;
    if (!strip || typeof ResizeObserver === 'undefined') {
      return;
    }
    this.observer = new ResizeObserver(() => this.check());
    this.observer.observe(strip);
  }

  /** Expands the strip so it is measured again, as after a language change. */
  remeasure() {
    if (this.collapsed) {
      this.collapsed = false;
      this.changed();
      this.check();
    }
  }

  stop() {
    this.observer?.disconnect();
    this.observer = undefined;
    this.strip = undefined;
  }

  private check() {
    const strip = this.strip;
    if (!strip || !this.observer) {
      return;
    }
    const style = getComputedStyle(strip);
    if (!this.collapsed) {
      const gap = parseFloat(style.columnGap) || 0;
      let width = 0;
      Array.from(strip.children).forEach(child => {
        const childWidth = child.getBoundingClientRect().width;
        if (childWidth > 0) {
          const childStyle = getComputedStyle(child);
          width += childWidth + gap + (parseFloat(childStyle.marginLeft) || 0) + (parseFloat(childStyle.marginRight) || 0);
          // Labels change width when the language changes.
          this.observer!.observe(child);
        }
      });
      this.widthNeeded = width;
    }
    const available = strip.clientWidth - (parseFloat(style.paddingLeft) || 0) - (parseFloat(style.paddingRight) || 0);
    const collapsed = this.widthNeeded > available;
    if (collapsed !== this.collapsed) {
      this.collapsed = collapsed;
      this.changed();
    }
  }
}

/**
 * Properties of an option shown in TopBarComponent.
 */
export interface MenuOptionData {
  /**
   * Text that will be shown in the button.
   */
  name: string;
  /**
   * Icon that will be shown in the button.
   */
  icon: string;
  /**
   * Unique string to identify the option if the user selects it.
   */
  actionName: string;
  disabled?: boolean;
}

/**
 * Data about the current vpn protection.
 */
interface VpnData {
  /**
   * Translatable var with the current state of the VPN.
   */
  state: string;
  /**
   * CSS class that must be used for showing the current state of the VPN.
   */
  stateClass: string;
  /**
   * Current latency.
   */
  latency: number;
  /**
   * Current upload speed.
   */
  uploadSpeed: number;
  /**
   * Current download speed.
   */
  downloadSpeed: number;
}

/**
 * Top bar shown by most of the pages. It shows a list of tabs, a button for refreshing the
 * currently displayed data and a menu button. The design is responsive, but it is advisable
 * to use only a maximum of 3 tabs with short texts, to avoid some problems.
 */
@Component({
    selector: 'app-top-bar',
    templateUrl: './top-bar.component.html',
    styleUrls: ['./top-bar.component.scss'],
    standalone: false,
    changeDetection: ChangeDetectionStrategy.OnPush
})
export class TopBarComponent implements OnInit, OnDestroy {
  /**
   * Deactivates the mouse events.
   */
  @Input() disableMouse = false;

  /**
   * Elements to show in the title. The idea is to show the path of the current page.
   */
  @Input() titleParts!: string[];
  /**
   * When set, replaces the translated titleParts text with a structured
   * "label + identifier" pair — used by the visor detail page so the
   * visor's identity (label + PK) stays visible across every tab.
   * label renders large in the title slot; identifier renders below
   * it as a copy-to-clipboard text. Either can be empty.
   */
  @Input() pageHeaderLabel?: string;
  @Input() pageHeaderIdentifier?: string;
  /**
   * List with the tabs to show.
   */
  @Input() tabsData!: TabButtonData[];
  /**
   * Optional persistent top-level navigation row rendered ABOVE the page tabs
   * (visor list / rewards / resources / …). Shown on node pages so the hypervisor
   * navigation stays visible instead of being replaced by the per-node tabs.
   * Active tab is highlighted by routerLinkActive (URL match), not selectedTabIndex.
   */
  @Input() homeTabsData?: TabButtonData[];
  /**
   * Optional visor-switcher row: one horizontally-scrollable chip per visor in the
   * hypervisor's list (first = local visor). Lets the user jump between visors'
   * pages without backing out to the list. Active chip via routerLinkActive.
   */
  @Input() switcherTabsData?: TabButtonData[];

  /**
   * True on node (detail) pages that have both the persistent home nav and the
   * visor switcher: there the switcher row is rendered under the home nav and
   * REPLACES the node-identity (back + PK) title row, so the title is hidden.
   */
  get switcherReplacesTitle(): boolean {
    return !!(this.homeTabsData && this.homeTabsData.length &&
      this.switcherTabsData && this.switcherTabsData.length);
  }

  /**
   * Index of the currently selected tab.
   */
  @Input() selectedTabIndex = 0;
  /**
   * List with the options to show.
   */
  @Input() optionsData!: MenuOptionData[] | null;
  /**
   * Text for the translatable pipe to be shown in the return button. The return button is only
   * shown if this var has a valid value. If the return button is pressed, the optionSelected
   * event is emited with null as value.
   */
  @Input() returnText!: string;

  /**
   * Seconds since the last time the data was updated.
   */
  @Input() secondsSinceLastUpdate!: number;
  /**
   * Makes the refresh button to show a loading animation.
   */
  @Input() showLoading!: boolean;
  /**
   * Makes the refresh button to show an alert icon, to inform that there was an error
   * updating the data. It also activates a tooltip in which he user can see how often
   * the system retries to get the data.
   */
  @Input() showAlert!: boolean;
  /**
   * How often the system automatically refreshes the data, in seconds.
   */
  @Input() refeshRate = -1;
  @Input() showUpdateButton = true;

  /**
   * Public key of the local visor. If set, the vpn info is shown instead of the refresh button.
   */
  @Input() set localVpnKey(val: string) {
    this.localVpnKeyInternal = val;

    // Start or stop getting and showing the info about the vpn client app.
    if (val) {
      this.startGettingVpnInfo();
    } else {
      this.stopGettingVpnInfo();
    }
  }
  private localVpnKeyInternal = '';

  /**
   * Event for when the user presses the update button.
   */
  @Output() refreshRequested = new EventEmitter();
  /**
   * Event for when the user selects an option from the menu. It return the value of the
   * actionName property of the selected option or null, if the back button was pressed.
   */
  @Output() optionSelected = new EventEmitter<string | null>();

  hideLanguageButton = true;
  // Currently selecte language.
  language!: LanguageData | undefined;

  // Data about the current state of the vpn client app.
  vpnData!: VpnData;
  // If the vpn data must be shown.
  showVpnInfo = false;
  // If the state of the vpn client app has already been obtained for the first time.
  initialVpnStateObtained = false;
  // State of the vpn the last time it was checked.
  lastVpnState = '';
  // If the animation of the vpn state changes must be shown one time. Must be true only after
  // the first state change was detected. For running the animation again, this var is set to
  // false and then to true again, after a moment.
  showVpnStateAnimation = false;
  // If the control with the animation for the vpn state dot must be shown one time. For
  // running the animation again, this var is set to false and then to true again, after a moment.
  showVpnStateAnimatedDot = true;
  // If the VPN data speed stats must be shown in bits (true) or bytes (false).
  showVpnDataStatsInBits = true;
  // Allows to know if the app is being accessed from a remote localtion.
  remoteAccess = false;
  // If there was an error the last time the vpn app status was checked.
  errorsConnectingToVpn = false;
  // Shows the Mac shortcut in the command palette hint.
  readonly paletteMac = paletteIsMac();

  // Collapse the collapsible home tabs into the "More" menu when their strip
  // does not fit on one row: the page tab strip and the node pages' home row.
  readonly tabStripFit = new TabStripFit(() => this.changeDetectorRef.detectChanges());
  readonly homeNavFit = new TabStripFit(() => this.changeDetectorRef.detectChanges());
  get tabsCollapsible(): boolean {
    return !!this.tabsData && this.tabsData.some(t => t.collapsible && !t.hidden);
  }
  @ViewChild('tabStrip') set tabStrip(el: ElementRef<HTMLElement> | undefined) {
    this.tabStripFit.watch(el?.nativeElement);
  }
  @ViewChild('homeNavStrip') set homeNavStrip(el: ElementRef<HTMLElement> | undefined) {
    this.homeNavFit.watch(el?.nativeElement);
  }

  /** The same page in the server rendered UI at the root (pkg/visor/ui2). */
  get ui2Href(): string {
    const m = /^\/nodes\/([0-9a-f]{66})(?:\/([a-z-]+))?/.exec(this.router.url || '');

    return m ? '../visors/' + m[1] + '/' + (m[2] || 'info') : '../';
  }

  private langSubscriptionsGroup: Subscription[] = [];
  private vpnDataSubscription!: Subscription;
  private showVpnStateChangeAnimationSubscription!: Subscription;
  private showVpnStateAnimatedDotSubscription!: Subscription;
  private errorsConnectingToVpnSubscription!: Subscription;

  constructor(
    private languageService: LanguageService,
    private dialog: MatDialog,
    private router: Router,
    private vpnClientService: VpnClientService,
    private vpnSavedDataService: VpnSavedDataService,
    public appMode: AppModeService,
    private storageService: StorageService,
    private paletteService: CommandPaletteService,
    private changeDetectorRef: ChangeDetectorRef,
  ) { }

  /** Show the per-visor switcher as a full row of tabs (Settings opt-in) vs the
   *  compact dropdown (default). */
  get showVisorSwitcherRow(): boolean {
    return this.storageService.getShowVisorSwitcherRow();
  }

  /** Navigate to the visor list / front page (from the ☰ menu). */
  goHome(): void {
    this.router.navigate(['/nodes', 'list', '1']);
  }

  openPalette(): void {
    this.paletteService.open();
  }

  ngOnInit() {
    this.langSubscriptionsGroup.push(this.languageService.currentLanguage.subscribe(lang => {
      this.language = lang;
      this.tabStripFit.remeasure();
      this.homeNavFit.remeasure();
      this.changeDetectorRef.markForCheck();
    }));

    this.langSubscriptionsGroup.push(this.languageService.languages.subscribe(langs => {
      if (langs.length > 1) {
        this.hideLanguageButton = false;
      } else {
        this.hideLanguageButton = true;
      }
      this.changeDetectorRef.markForCheck();
    }));

    // Check if the app is being accessed from a remote localtion.
    const currentHost = window.location.hostname;
    if (!currentHost.toLowerCase().includes('localhost') && !currentHost.toLowerCase().includes('127.0.0.1')) {
      this.remoteAccess = true;
    }
  }

  ngOnDestroy() {
    this.langSubscriptionsGroup.forEach(sub => sub.unsubscribe());
    this.refreshRequested.complete();
    this.optionSelected.complete();
    this.stopGettingVpnInfo();
    this.tabStripFit.stop();
    this.homeNavFit.stop();
  }

  // Start getting and showing the vpn info.
  startGettingVpnInfo() {
    this.showVpnInfo = true;
    this.vpnClientService.initialize(this.localVpnKeyInternal);

    // Update the data units.
    this.updateVpnDataStatsUnit();

    // Get the data.
    this.vpnDataSubscription = this.vpnClientService.backendState.subscribe(data => {
      if (data) {
        this.vpnData = {
          state: '',
          stateClass: '',
          latency: data.vpnClientAppData.connectionData ? data.vpnClientAppData.connectionData.latency : 0,
          downloadSpeed: data.vpnClientAppData.connectionData ? data.vpnClientAppData.connectionData.downloadSpeed : 0,
          uploadSpeed: data.vpnClientAppData.connectionData ? data.vpnClientAppData.connectionData.uploadSpeed : 0,
        };

        // Use the correct state vars.
        if (data.vpnClientAppData.appState === AppState.Stopped) {
          this.vpnData.state = 'vpn.connection-info.state-disconnected';
          this.vpnData.stateClass = 'red-clear-text';
        } else if (data.vpnClientAppData.appState === AppState.Connecting) {
          this.vpnData.state = 'vpn.connection-info.state-connecting';
          this.vpnData.stateClass = 'yellow-clear-text';
        } else if (data.vpnClientAppData.appState === AppState.Running) {
          this.vpnData.state = 'vpn.connection-info.state-connected';
          this.vpnData.stateClass = 'green-clear-text';
        } else if (data.vpnClientAppData.appState === AppState.ShuttingDown) {
          this.vpnData.state = 'vpn.connection-info.state-disconnecting';
          this.vpnData.stateClass = 'yellow-clear-text';
        } else if (data.vpnClientAppData.appState === AppState.Reconnecting) {
          this.vpnData.state = 'vpn.connection-info.state-reconnecting';
          this.vpnData.stateClass = 'yellow-clear-text';
        }

        // Include the VPN state change animation only if the state was changed.
        if (!this.initialVpnStateObtained) {
          this.initialVpnStateObtained = true;
          this.lastVpnState = this.vpnData.state;
        } else {
          if (this.lastVpnState !== this.vpnData.state) {
            this.lastVpnState = this.vpnData.state;

            this.showVpnStateAnimation = false;
            if (this.showVpnStateChangeAnimationSubscription) {
              this.showVpnStateChangeAnimationSubscription.unsubscribe();
            }
            this.showVpnStateChangeAnimationSubscription = of(0).pipe(delay(1)).subscribe(() => {
 this.showVpnStateAnimation = true; this.changeDetectorRef.markForCheck(); 
});
          }
        }

        // Make the state dot blink after receiving an update.
        this.showVpnStateAnimatedDot = false;
        if (this.showVpnStateAnimatedDotSubscription) {
          this.showVpnStateAnimatedDotSubscription.unsubscribe();
        }
        this.showVpnStateAnimatedDotSubscription = of(0).pipe(delay(1)).subscribe(() => {
 this.showVpnStateAnimatedDot = true; this.changeDetectorRef.markForCheck(); 
});
      }
      this.changeDetectorRef.markForCheck();
    });

    // Check if there are errors getting the updates.
    this.errorsConnectingToVpnSubscription = this.vpnClientService.errorsConnecting.subscribe(errorsFound => {
      this.errorsConnectingToVpn = errorsFound;
      this.changeDetectorRef.markForCheck();
    });
  }

  // Stop getting and showing the vpn info.
  stopGettingVpnInfo() {
    this.showVpnInfo = false;

    if (this.vpnDataSubscription) {
      this.vpnDataSubscription.unsubscribe();
    }

    if (this.errorsConnectingToVpnSubscription) {
      this.errorsConnectingToVpnSubscription.unsubscribe();
    }
  }

  // Gets the name of the translatable var that must be used for showing a latency value. This
  // allows to add the correct measure suffix.
  getLatencyValueString(latency: number): string {
    return VpnHelpers.getLatencyValueString(latency);
  }

  // Gets the string value to show in the UI a latency value with an adecuate number of decimals.
  // This function converts the value from ms to segs, if appropriate, so the value must be shown
  // using the var returned by getLatencyValueString.
  getPrintableLatency(latency: number): string {
    return VpnHelpers.getPrintableLatency(latency);
  }

  // Called when the user selects an option from the menu.
  requestAction(name: string | null) {
    this.optionSelected.emit(name);
  }

  // Opens the language selection modal window.
  openLanguageWindow() {
    SelectLanguageComponent.openDialog(this.dialog);
  }

  sendRefreshEvent() {
    this.refreshRequested.emit();
  }

  openTabSelector() {
    // Create an option for every tab.
    // Hidden tabs are left out, so remember which tab each option opens.
    const options: SelectableOption[] = [];
    const optionTabIndexes: number[] = [];
    this.tabsData.forEach((tab, i) => {
      if (tab.hidden) {
        return;
      }
      options.push({
        label: tab.label,
        icon: tab.icon,
      });
      optionTabIndexes.push(i);
    });

    // Open the option selection modal window.
    SelectOptionComponent.openDialog(this.dialog, options, 'tabs-window.title').afterClosed().subscribe((result: number) => {
      if (result) {
        result = optionTabIndexes[result - 1];
        if (result !== this.selectedTabIndex) {
          const destination = this.tabsData[result].linkParts;
          if (destination) {
            this.router.navigate(destination);
          }
        }
      }
      this.changeDetectorRef.markForCheck();
    });
  }

  /**
   * Makes the UI show the VPN data speed stats in bits or bytes, as specified in the settings.
   */
  updateVpnDataStatsUnit() {
    const units: DataUnits = this.vpnSavedDataService.getDataUnitsSetting();
    if (units === DataUnits.BitsSpeedAndBytesVolume || units === DataUnits.OnlyBits) {
      this.showVpnDataStatsInBits = true;
    } else {
      this.showVpnDataStatsInBits = false;
    }
  }
}
