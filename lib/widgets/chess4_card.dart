import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:url_launcher/url_launcher.dart';

import '../theme.dart';

/// Открыть КБЖУ Трекер по ссылке «winterkbju://chess4?…». false — КБЖУ не установлен / не ответил.
Future<bool> openInKbju(String query) async {
  try {
    return await launchUrl(Uri.parse('winterkbju://chess4?$query'), mode: LaunchMode.externalApplication);
  } catch (_) {
    return false;
  }
}

/// Шахматы на четверых из КБЖУ Трекера: карточка позиции (код «WC4POS:…»)
/// и приглашения за стол («WC4GAME:…») прямо в сообщении.

const _armyColors = [Color(0xFFE5484D), Color(0xFF3E7BFA), Color(0xFFF2C230), Color(0xFF30A46C), Color(0xFF8E8E93)];
const _armyNames = ['Красные', 'Синие', 'Жёлтые', 'Зелёные'];
const _glyphs = ['', '♟', '♞', '♝', '♜', '♛', '♚', '♛'];

bool _valid(int r, int c) => r >= 0 && r < 14 && c >= 0 && c < 14 && !((r < 3 || r > 10) && (c < 3 || c > 10));

/// Разобранная позиция: клетка → (хозяин, фигура).
class Chess4Pos {
  Chess4Pos(this.cells, this.turn, this.teams, this.variant, this.points, this.out);
  final Map<int, (int, int)> cells;
  final int turn;
  final bool teams;
  final int variant;
  final List<int> points;
  final Set<int> out;

  static final _re = RegExp(r'WC4POS:([A-Za-z0-9_\-]+)');

  static String? find(String text) => _re.firstMatch(text)?.group(0);

  static Chess4Pos? parse(String text) {
    final m = _re.firstMatch(text);
    if (m == null) return null;
    try {
      final j = jsonDecode(utf8.decode(base64Url.decode(base64Url.normalize(m.group(1)!)))) as Map;
      final b = '${j['b']}';
      final cells = <int, (int, int)>{};
      var s = 0;
      void skip() {
        while (s < 196 && !_valid(s ~/ 14, s % 14)) {
          s++;
        }
      }

      var k = 0;
      while (k < b.length) {
        final ch = b.codeUnitAt(k);
        if (ch >= 48 && ch <= 57) {
          var n = 0;
          while (k < b.length && b.codeUnitAt(k) >= 48 && b.codeUnitAt(k) <= 57) {
            n = n * 10 + b.codeUnitAt(k) - 48;
            k++;
          }
          for (var i = 0; i < n; i++) {
            skip();
            s++;
          }
          continue;
        }
        if (k + 1 >= b.length) return null;
        final o = 'rbygx'.indexOf(b[k]);
        final t = '.PNBRQKW'.indexOf(b[k + 1]);
        if (o < 0 || t <= 0) return null;
        skip();
        if (s >= 196) return null;
        cells[s] = (o, t);
        s++;
        k += 2;
      }
      final pts = [for (final p in (j['p'] as List? ?? const [])) (p as num).toInt()];
      return Chess4Pos(
        cells,
        ((j['t'] as num?) ?? 0).toInt().clamp(0, 3),
        ((j['m'] as num?) ?? 0).toInt() == 1,
        ((j['v'] as num?) ?? 0).toInt(),
        pts.length == 4 ? pts : const [0, 0, 0, 0],
        {for (final o in (j['o'] as List? ?? const [])) (o as num).toInt()},
      );
    } catch (_) {
      return null;
    }
  }
}

class _MiniBoard extends CustomPainter {
  _MiniBoard(this.pos);
  final Chess4Pos pos;

  @override
  void paint(Canvas canvas, Size size) {
    final cell = size.width / 14;
    const light = Color(0xFFE8EDF2), dark = Color(0xFFA9B6C3);
    for (var r = 0; r < 14; r++) {
      for (var c = 0; c < 14; c++) {
        if (!_valid(r, c)) continue;
        // Красные снизу: строка 0 — внизу.
        final rect = Rect.fromLTWH(c * cell, (13 - r) * cell, cell, cell);
        canvas.drawRect(rect, Paint()..color = (r + c).isEven ? dark : light);
      }
    }
    for (final e in pos.cells.entries) {
      final r = e.key ~/ 14, c = e.key % 14;
      final (o, t) = e.value;
      final tp = TextPainter(
        text: TextSpan(
          text: _glyphs[t],
          style: TextStyle(fontSize: cell * 0.86, color: _armyColors[o], height: 1, shadows: const [Shadow(blurRadius: 1.5, color: Color(0xCC000000))]),
        ),
        textDirection: TextDirection.ltr,
      )..layout();
      tp.paint(canvas, Offset(c * cell + (cell - tp.width) / 2, (13 - r) * cell + (cell - tp.height) / 2));
    }
  }

  @override
  bool shouldRepaint(_MiniBoard old) => old.pos != pos;
}

/// Карточка позиции: доска, чей ход, кнопка «Скопировать код».
class Chess4PosCard extends StatelessWidget {
  const Chess4PosCard({super.key, required this.text, required this.pos, required this.color, this.width = 260});
  final String text;
  final Chess4Pos pos;
  final Color color;
  final double width;

  @override
  Widget build(BuildContext context) {
    final code = Chess4Pos.find(text) ?? '';
    final note = text.replaceAll(code, '').trim();
    final mode = pos.teams ? '2 на 2' : 'каждый сам за себя';
    final variant = switch (pos.variant) { 1 => ' · Царь горы', 2 => ' · 960', _ => '' };
    final side = width.clamp(160.0, 320.0);
    return Container(
      margin: const EdgeInsets.only(top: 2),
      padding: const EdgeInsets.all(8),
      decoration: BoxDecoration(color: W.surface2, borderRadius: BorderRadius.circular(12), border: Border.all(color: W.border)),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          if (note.isNotEmpty) Padding(padding: const EdgeInsets.only(bottom: 6), child: Text(note, style: TextStyle(color: color))),
          Text('♟ Позиция · шахматы на четверых', style: TextStyle(color: W.text, fontWeight: FontWeight.w700)),
          Text('$mode$variant · ход: ${_armyNames[pos.turn].toLowerCase()}', style: W.small),
          const SizedBox(height: 6),
          SizedBox(width: side, height: side, child: CustomPaint(painter: _MiniBoard(pos))),
          if (!pos.teams && pos.points.any((p) => p > 0))
            Padding(
              padding: const EdgeInsets.only(top: 4),
              child: Wrap(spacing: 10, children: [
                for (var p = 0; p < 4; p++)
                  Text('${pos.points[p]}', style: TextStyle(color: _armyColors[pos.out.contains(p) ? 4 : p], fontWeight: FontWeight.w800)),
              ]),
            ),
          const SizedBox(height: 6),
          SizedBox(
            width: side,
            child: FilledButton.icon(
              icon: const Icon(Icons.open_in_new, size: 16),
              label: const Text('Открыть в КБЖУ'),
              onPressed: () async {
                if (await openInKbju('pos=${Uri.encodeComponent(code)}')) return;
                await Clipboard.setData(ClipboardData(text: code));
                if (context.mounted) toast(context, 'Не открылось — код скопирован. В КБЖУ: Шахматы на четверых → Доска для анализа → «Открыть»');
              },
            ),
          ),
          SizedBox(
            width: side,
            child: TextButton.icon(
              icon: const Icon(Icons.copy, size: 16),
              label: const Text('Скопировать код'),
              onPressed: () async {
                await Clipboard.setData(ClipboardData(text: code));
                if (context.mounted) toast(context, 'Скопировано. В КБЖУ открой Шахматы на четверых → Доска для анализа и нажми «Открыть»');
              },
            ),
          ),
        ],
      ),
    );
  }
}

/// Приглашение за стол или в турнир (сервер присылает его от имени хозяина).
class Chess4InviteCard extends StatelessWidget {
  const Chess4InviteCard({super.key, required this.text, required this.color});
  final String text;
  final Color color;

  static final _re = RegExp(r'\s*WC4(GAME|TOURN):([A-Za-z0-9]+)\s*');
  static bool matches(String text) => _re.hasMatch(text);

  @override
  Widget build(BuildContext context) {
    final m = _re.firstMatch(text);
    final body = text.replaceAll(_re, '').trim();
    final tourn = m?.group(1) == 'TOURN';
    final id = m?.group(2) ?? '';
    return Container(
      margin: const EdgeInsets.only(top: 2),
      padding: const EdgeInsets.all(10),
      decoration: BoxDecoration(color: W.surface2, borderRadius: BorderRadius.circular(12), border: Border.all(color: _armyColors[2].withValues(alpha: 0.7))),
      child: Row(mainAxisSize: MainAxisSize.min, children: [
        SizedBox(
          width: 34,
          height: 34,
          child: GridView.count(
            crossAxisCount: 2,
            physics: const NeverScrollableScrollPhysics(),
            mainAxisSpacing: 2,
            crossAxisSpacing: 2,
            children: [for (final c in _armyColors.take(4)) DecoratedBox(decoration: BoxDecoration(color: c, borderRadius: BorderRadius.circular(3)))],
          ),
        ),
        const SizedBox(width: 10),
        Flexible(
          child: Column(mainAxisSize: MainAxisSize.min, crossAxisAlignment: CrossAxisAlignment.start, children: [
            Text(body, style: TextStyle(color: W.text)),
            const SizedBox(height: 6),
            FilledButton.icon(
              icon: const Icon(Icons.open_in_new, size: 16),
              label: Text(tourn ? 'Открыть турнир в КБЖУ' : 'Открыть стол в КБЖУ'),
              onPressed: () async {
                if (await openInKbju(tourn ? 'tourn=$id' : 'game=$id')) return;
                if (context.mounted) toast(context, 'Не открылось — открой КБЖУ Трекер → Шахматы → Шахматы на четверых → По сети');
              },
            ),
          ]),
        ),
      ]),
    );
  }
}
