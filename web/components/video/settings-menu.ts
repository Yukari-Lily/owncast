/* eslint-disable max-classes-per-file */
export function createVideoSettingsMenuButton(
  player,
  videojs,
  qualities,
  latencyItemPressed: () => boolean,
  getLatencyEnabled: () => boolean,
): any {
  const safeQualities = Array.isArray(qualities) ? qualities : [];
  const VjsMenuItem = videojs.getComponent('MenuItem');
  const MenuItem = videojs.getComponent('MenuItem');
  const MenuButtonClass = videojs.getComponent('MenuButton');

  class MenuSeparator extends VjsMenuItem {
    // eslint-disable-next-line no-useless-constructor
    constructor(p: any, options: { selectable: boolean }) {
      super(p, options);
    }

    createEl(tag = 'button', props = {}, attributes = {}) {
      const el = super.createEl(tag, props, attributes);
      el.innerHTML = '<hr style="opacity: 0.3; margin-left: 10px; margin-right: 10px;" />';
      return el;
    }
  }

  class MenuButton extends MenuButtonClass {
    constructor() {
      super(player);
    }

    // eslint-disable-next-line class-methods-use-this
    createItems() {
      const tech = player.tech({ IWillNotUseThisInPlugins: true });
      const supportsLatencyCompensator = Boolean(tech && tech.vhs);
      const clickEvent = 'ontouchstart' in window ? 'touchend' : 'click';

      const lowLatencyItem = new MenuItem(player, {
        selectable: true,
        label: 'minimize latency (experimental)',
      });
      lowLatencyItem.selected(getLatencyEnabled());
      lowLatencyItem.on(clickEvent, () => {
        if (player.isDisposed?.()) return;
        const enabled: boolean = latencyItemPressed();
        lowLatencyItem.selected(enabled);
      });

      const separator = new MenuSeparator(player, {
        selectable: false,
      });

      const defaultAutoItem = new MenuItem(player, {
        selectable: true,
        selected: true,
        label: 'Auto',
      });

      const items = [];
      const seenIndices = new Set<number>();
      safeQualities.forEach(item => {
        if (!item || !Number.isInteger(item.index) || item.index < 0) return;
        if (seenIndices.has(item.index)) return;
        seenIndices.add(item.index);
        items[item.index] = new MenuItem(player, {
          selectable: true,
          label: item.name,
        });
      });

      for (let i = 0; i < items.length; i += 1) {
        const item = items[i];
        if (item) {
          // Quality selected
          item.on(clickEvent, () => {
            // If for some reason tech doesn't exist, then don't do anything
            if (!tech?.vhs) {
              console.warn('Invalid attempt to access null player tech');
              return;
            }
            // Only enable and highlight this single, selected representation.
            tech.vhs.representations().forEach((rep, index) => {
              const isCurrent: boolean = index === i;
              rep.enabled(isCurrent);
              items[index]?.selected(isCurrent);
            });
            defaultAutoItem.selected(false);
          });
        }
      }

      defaultAutoItem.on(clickEvent, () => {
        if (!tech?.vhs) return;
        // Re-enable all representations.
        tech.vhs.representations().forEach(rep => {
          rep.enabled(true);
        });
        // Only highlight "Auto"
        items.forEach(item => item?.selected(false));
        defaultAutoItem.selected(true);
      });

      const validItems = items.filter(Boolean);

      // Only show the quality selector if there is more than one option.
      if (validItems.length < 2 && supportsLatencyCompensator) {
        return [lowLatencyItem];
      }

      if (validItems.length > 1 && supportsLatencyCompensator) {
        return [defaultAutoItem, ...validItems, separator, lowLatencyItem];
      }
      if (!supportsLatencyCompensator && validItems.length <= 1) {
        return [];
      }

      return [defaultAutoItem, ...validItems];
    }
  }

  // Instantiate directly without registering the closure-scoped subclass globally.
  const menuButton = new MenuButton();
  menuButton.el().setAttribute('aria-label', 'Settings');
  menuButton.addClass('vjs-quality-selector');

  return menuButton;
}
