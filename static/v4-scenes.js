const skins = ['mountain', 'ink'];
const skinNames = ['雾蓝山川', '黑白留白'];
const skinShortNames = ['雾蓝', '黑白'];

function landscape() {
    let seed = 51;
    const rand = () => ((seed = (seed * 16807) % 2147483647) / 2147483647 - 0.5);
    let s =
        '<svg class="art" viewBox="0 0 1120 224" preserveAspectRatio="none" aria-hidden="true"><defs><linearGradient id="sky" x2="0" y2="1"><stop stop-color="#9bcaff"/><stop offset=".62" stop-color="#eaf6ff"/></linearGradient><linearGradient id="fog"><stop stop-color="#eff6ff"/><stop offset=".29" stop-color="#eff6ff" stop-opacity="1"/><stop offset=".74" stop-color="#eff6ff" stop-opacity="0"/></linearGradient><radialGradient id="light"><stop stop-color="#fff"/><stop offset="1" stop-color="#fff" stop-opacity="0"/></radialGradient></defs><path fill="url(#sky)" d="M0 0h1120v224H0z"/><ellipse fill="url(#light)" cx="873" cy="85" rx="220" ry="112"/><circle fill="white" cx="873" cy="83" r="31"/>';
    function ridge(x, y, X, Y, a) {
        if (X - x < 1.5) return 'L' + X.toFixed(1) + ' ' + Y.toFixed(1);
        const m = (x + X) / 2;
        const h = (y + Y) / 2 + rand() * a;
        return ridge(x, y, m, h, a * 0.61) + ridge(m, h, X, Y, a * 0.61);
    }
    [
        [152, 139, 114, 127, 93, 123, 102, 76, 92, '#a3caf4', '#edf7ff'],
        [158, 121, 145, 117, 136, 148, 127, 106, 82, '#76b0eb', '#eaf5ff'],
        [126, 138, 124, 146, 173, 151, 139, 104, 112, '#5796e3', '#d3ebff'],
        [165, 143, 176, 163, 184, 195, 156, 142, 113, '#3179d2', '#b8dbff'],
        [150, 182, 178, 206, 223, 197, 183, 154, 144, '#2463bf', '#89baff'],
        [219, 201, 223, 244, 239, 221, 199, 189, 154, '#164daa', '#508be1'],
    ].forEach((p, i) => {
        let d = 'M320 ' + p[0];
        for (let j = 0; j < 8; j++) {
            d += ridge(320 + 100 * j, p[j], 420 + 100 * j, p[j + 1], i < 3 ? 27 : 16);
        }
        s +=
            '<defs><linearGradient id="m' + i + '" x2="0" y2="1"><stop stop-color="' + p[9] +
            '"/><stop offset=".8" stop-color="' + p[10] + '"/></linearGradient></defs><path fill="url(#m' + i +
            ')" d="' + d + 'V246H320Z"/>';
        if (i < 5) {
            for (let j = 0; j < 6; j++) {
                s +=
                    '<ellipse fill="url(#light)" opacity=".43" cx="' + (820 + rand() * 480) +
                    '" cy="' + (136 + 16 * i + rand() * 22) + '" rx="155" ry="9"/>';
            }
        }
    });
    return (
        s +
        '<path fill="url(#fog)" d="M0 0h1120v224H0z"/>' +
        [
            [704, 66, 0.75],
            [738, 47, 1],
            [755, 72, 0.55],
            [787, 54, 0.45],
            [681, 78, 0.42],
        ]
            .map(
                ([x, y, z]) =>
                    '<path transform="translate(' + x + ' ' + y + ') scale(' + z +
                    ')" fill="#396197" d="M-11-3Q-5-4 0 1Q3-6 11-6Q4-4 0 4Q-4-1-11-3"/>'
            )
            .join('') +
        '</svg>'
    );
}

const art = landscape();

function inkBars() {
    let s = '<rect width="560" height="210" fill="white"/>';
    for (let x = 12; x < 552; x += 8) {
        const h =
            11 +
            (Math.sin(x * 0.03) + 1) * 12 +
            (Math.cos(x * 0.065) + 1) * 9 +
            (Math.sin(x * 0.16) + 1) * 5 +
            Math.sin(x * 0.9) * 6;
        s +=
            '<rect x="' + x + '" y="' + (105 - h) + '" width="3" height="' + (2 * h) +
            '" rx="1.5" fill="' + (x > 436 ? '#c8cdcf' : '#161919') + '"/>';
    }
    return '<svg aria-hidden="true" class="scene" viewBox="0 0 560 210" preserveAspectRatio="xMidYMid meet">' + s + '</svg>';
}

const inkArt = inkBars();

function illustration(i) {
    return i === 1 ? inkArt : art;
}

function toggleSkin() {
    pref.skin = pref.skin === 1 ? 0 : 1;
    savePref();
    render();
    toast('已切换主题：' + skinNames[pref.skin]);
}
