const skins = ['peach', 'mountain', 'ink', 'orbit'];
const skinNames = ['桃桃云朵', '雾蓝山川', '黑白留白', '星际夜航'];

function landscape() {
    let seed = 51;
    const rand = () => ((seed = (seed * 16807) % 2147483647) / 2147483647 - 0.5);
    let s =
        '<svg class="art" viewBox="0 0 1120 224" preserveAspectRatio="none"><defs><linearGradient id="sky" x2="0" y2="1"><stop stop-color="#9bcaff"/><stop offset=".62" stop-color="#eaf6ff"/></linearGradient><linearGradient id="fog"><stop stop-color="#eff6ff"/><stop offset=".29" stop-color="#eff6ff" stop-opacity="1"/><stop offset=".74" stop-color="#eff6ff" stop-opacity="0"/></linearGradient><radialGradient id="light"><stop stop-color="#fff"/><stop offset="1" stop-color="#fff" stop-opacity="0"/></radialGradient></defs><path fill="url(#sky)" d="M0 0h1120v224H0z"/><ellipse fill="url(#light)" cx="873" cy="85" rx="220" ry="112"/><circle fill="white" cx="873" cy="83" r="31"/>';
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
            '<defs><linearGradient id="m' +
            i +
            '" x2="0" y2="1"><stop stop-color="' +
            p[9] +
            '"/><stop offset=".8" stop-color="' +
            p[10] +
            '"/></linearGradient></defs><path fill="url(#m' +
            i +
            ')" d="' +
            d +
            'V246H320Z"/>';
        if (i < 5) {
            for (let j = 0; j < 6; j++) {
                s +=
                    '<ellipse fill="url(#light)" opacity=".43" cx="' +
                    (820 + rand() * 480) +
                    '" cy="' +
                    (136 + 16 * i + rand() * 22) +
                    '" rx="155" ry="9"/>';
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
                    '<path transform="translate(' +
                    x +
                    ' ' +
                    y +
                    ') scale(' +
                    z +
                    ')" fill="#396197" d="M-11-3Q-5-4 0 1Q3-6 11-6Q4-4 0 4Q-4-1-11-3"/>'
            )
            .join('') +
        '</svg>'
    );
}

const art = landscape();

function illustration(i, preview = false) {
    if (i === 1 && !preview) return art;
    const star = (x, y, r, c) =>
        '<path fill="' +
        c +
        '" transform="translate(' +
        x +
        ' ' +
        y +
        ') scale(' +
        r +
        ')" d="M0-12Q1-1 10 0Q1 1 0 12Q-1 1-10 0Q-1-1 0-12"/>';
    let s = '';
    if (i === 0) {
        s +=
            '<rect width="560" height="210" fill="#ffe6e9"/><g fill="none" stroke-width="12"><path stroke="#ffabb9" d="M285 158a116 116 0 0 1 232 0"/><path stroke="#ffcb96" d="M297 158a104 104 0 0 1 208 0"/><path stroke="#fff4b7" d="M309 158a92 92 0 0 1 184 0"/><path stroke="#acdace" d="M321 158a80 80 0 0 1 160 0"/><path stroke="#c7b8ed" d="M333 158a68 68 0 0 1 136 0"/></g>';
        s +=
            '<path fill="#fff5f4" d="M110 210Q123 164 172 178Q195 143 239 174H379Q393 127 445 142Q478 88 523 134Q560 111 705 154V590H295Q220 265 110 210Z"/><path fill="#ffcbd6" d="M391 218Q410 169 459 189Q502 136 695 162V520H395Z"/>';
        s +=
            '<g class="buddy" stroke="#7e4856" stroke-width="3.4" stroke-linejoin="round" stroke-linecap="round"><path fill="#fffdf9" d="M235 131C182 118 184 76 217 66C198 18 229 9 246 56Q262 52 277 57C294 6 327 26 304 69C338 86 328 121 292 131Z"/><path fill="none" stroke="#ffb4bd" stroke-width="8" d="M224 40l8 16m65-15-7 15"/><path fill="#fff" d="M182 177C126 177 142 113 183 126Q193 91 236 112Q268 95 296 116Q340 94 350 132C397 126 397 181 353 181Q330 206 298 184Q272 211 239 187Q212 205 182 177Z"/><g fill="#77414d" stroke="none"><ellipse cx="237" cy="81" rx="4" ry="6"/><ellipse cx="283" cy="81" rx="4" ry="6"/><ellipse cx="221" cy="92" rx="10" ry="5" fill="#ffb1ba"/><ellipse cx="299" cy="92" rx="10" ry="5" fill="#ffb1ba"/></g><path d="M253 87q3 6 7 0q4 6 7 0M246 150q5 8 10 0m12 0q5 8 10 0" fill="none"/><path fill="#fffdf9" d="M209 116c1-18 25-17 25 0s-25 16-25 0m79 0c1-18 25-17 25 0s-25 16-25 0"/><path fill="#ffdc79" d="M160 66q3-5 7 1l6 10 12 2q5 1 1 6l-8 8 2 13q0 5-6 2l-11-6-12 6q-6 2-5-4l3-12-9-9q-3-5 3-5l12-2z"/></g>';
        s +=
            star(111, 131, 1.1, '#ef849f') +
            star(356, 39, 0.85, '#fff') +
            star(416, 124, 1.2, '#ffb35f') +
            star(513, 53, 0.85, '#ec8098') +
            star(91, 65, 0.6, '#fff') +
            '<circle cx="132" cy="36" r="5" fill="#f8aeb9"/><circle cx="463" cy="159" r="5" fill="#fff"/>';
    } else if (i === 2) {
        s += '<rect width="560" height="210" fill="white"/>';
        for (let x = 12; x < 552; x += 8) {
            const h =
                11 +
                (Math.sin(x * 0.03) + 1) * 12 +
                (Math.cos(x * 0.065) + 1) * 9 +
                (Math.sin(x * 0.16) + 1) * 5 +
                Math.sin(x * 0.9) * 6;
            s +=
                '<rect x="' +
                x +
                '" y="' +
                (105 - h) +
                '" width="3" height="' +
                2 * h +
                '" rx="1.5" fill="' +
                (x > 436 ? '#c8cdcf' : '#161919') +
                '"/>';
        }
    } else if (i === 3) {
        s +=
            '<defs><radialGradient id="neb"><stop stop-color="#6050b8"/><stop offset="1" stop-color="#191e42"/></radialGradient><linearGradient id="orb" x1="0" y1="0" x2=".7" y2="1"><stop stop-color="#ffe4de"/><stop offset=".36" stop-color="#baa6ff"/><stop offset=".7" stop-color="#6a62db"/><stop offset="1" stop-color="#4f3b98"/></linearGradient></defs><rect width="560" height="210" fill="#191e42"/><ellipse cx="307" cy="103" rx="259" ry="154" fill="url(#neb)"/>';
        for (let j = 0; j < 46; j++) {
            s += star(35 + ((j * 147) % 510), 9 + ((j * 57) % 197), j % 8 === 1 ? 0.58 : 0.15, '#e2e7ff');
        }
        s +=
            '<g transform="rotate(-19 300 105)"><ellipse cx="300" cy="105" rx="169" ry="33" stroke="#a09de8" fill="none" stroke-width="1.4"/><circle cx="300" cy="105" r="73" fill="url(#orb)"/><path d="M165 105a135 21 0 0 0 270 0" fill="none" stroke="#d2c5ff" stroke-width="8"/><path d="M131 105a169 33 0 0 0 338 0" fill="none" stroke="#b7b0ff" stroke-width="1.5"/><circle cx="414" cy="130" r="8" fill="#ffdab4"/></g>';
    } else {
        return art.replace('class="art"', 'class="preview"').replace('0 0 1120 224', '580 0 540 224');
    }
    return (
        '<svg aria-hidden="true" class="' +
        (preview ? 'preview' : 'scene') +
        '" viewBox="' +
        (preview ? '85 0 415 210' : '0 0 560 210') +
        '" preserveAspectRatio="xMidYMid meet">' +
        s +
        '</svg>'
    );
}

function theme() {
    dialog(
        '选择外观',
        '<div id="themes">' +
            skinNames
                .map(
                    (n, i) =>
                        '<button class="' +
                        (i === pref.skin ? 'active' : '') +
                        '" onclick="setSkin(' +
                        i +
                        ')">' +
                        illustration(i, true) +
                        '<span>' +
                        n +
                        (i === pref.skin ? ic('check', 16) : '') +
                        '</span></button>'
                )
                .join('') +
            '</div>'
    );
}

function setSkin(i) {
    pref.skin = i;
    pref.dark = i === 3;
    savePref();
    modal.close();
    render();
}
