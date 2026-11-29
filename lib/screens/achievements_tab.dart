import 'package:flutter/material.dart';
import 'package:pocketbase/pocketbase.dart';

import '../api.dart';
import '../theme.dart';
import '../widgets/avatar.dart';

const monthsGen = ['января', 'февраля', 'марта', 'апреля', 'мая', 'июня', 'июля', 'августа', 'сентября', 'октября', 'ноября', 'декабря'];

/// «31-12» → «31 декабря». Пусто или мусор — пустая строка.
String birthdayText(String mmdd) {
  final m = RegExp(r'^(\d{2})-(\d{2})$').firstMatch(mmdd.trim());
  if (m == null) return '';
  final month = int.parse(m.group(1)!), day = int.parse(m.group(2)!);
  if (month < 1 || month > 12 || day < 1 || day > 31) return '';
  return '$day ${monthsGen[month - 1]}';
}

String birthdayIn(int days) => switch (days) {
      0 => 'сегодня! 🎉',
      1 => 'завтра',
      _ => 'через $days ${_dn(days)}',
    };

String _dn(int n) {
  final m10 = n % 10, m100 = n % 100;
  if (m10 == 1 && m100 != 11) return 'день';
  if (m10 >= 2 && m10 <= 4 && (m100 < 12 || m100 > 14)) return 'дня';
  return 'дней';
}

/// Выбор дня рождения (день и месяц, без года). Возвращает «ММ-ДД», «» — убрать, null — отмена.
Future<String?> pickBirthday(BuildContext context, String current) {
  final m = RegExp(r'^(\d{2})-(\d{2})$').firstMatch(current);
  var month = m == null ? 1 : int.parse(m.group(1)!);
  var day = m == null ? 1 : int.parse(m.group(2)!);
  return showDialog<String>(
    context: context,
    builder: (c) => StatefulBuilder(
      builder: (c, set) {
        const days = [31, 29, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31];
        if (day > days[month - 1]) day = days[month - 1];
        return AlertDialog(
          title: const Text('День рождения'),
          content: Column(mainAxisSize: MainAxisSize.min, children: [
            Text('Год не нужен. В этот день сервер поздравит тебя в группе «📢 Winter Hub».', style: W.small),
            const SizedBox(height: 12),
            Row(children: [
              DropdownButton<int>(
                value: day,
                items: [for (var d = 1; d <= days[month - 1]; d++) DropdownMenuItem(value: d, child: Text('$d'))],
                onChanged: (v) => set(() => day = v ?? day),
              ),
              const SizedBox(width: 12),
              Expanded(
                child: DropdownButton<int>(
                  isExpanded: true,
                  value: month,
                  items: [for (var i = 1; i <= 12; i++) DropdownMenuItem(value: i, child: Text(monthsGen[i - 1]))],
                  onChanged: (v) => set(() => month = v ?? month),
                ),
              ),
            ]),
          ]),
          actions: [
            if (current.isNotEmpty) TextButton(onPressed: () => Navigator.pop(c, ''), child: const Text('Убрать')),
            TextButton(onPressed: () => Navigator.pop(c), child: const Text('Отмена')),
            FilledButton(
              onPressed: () => Navigator.pop(c, '${month.toString().padLeft(2, '0')}-${day.toString().padLeft(2, '0')}'),
              child: const Text('Сохранить'),
            ),
          ],
        );
      },
    ),
  );
}

Future<bool> saveBirthday(BuildContext context, String value) async {
  try {
    final r = await Api.I.pb.collection('users').update(Api.I.myId, body: {'birthday': value});
    Api.I.users[r.id] = r;
    if (!r.data.containsKey('birthday') && context.mounted) {
      toast(context, 'Обнови Winter Chat Server через Winter Hub — старый не хранит дни рождения');
      return false;
    }
    return true;
  } catch (e) {
    if (context.mounted) toast(context, Api.errorText(e));
    return false;
  }
}

class Achievement {
  final String code, emoji, title, desc;
  const Achievement(this.code, this.emoji, this.title, this.desc);
}

/// Достижения пользователя: (все определения, коды полученных с датой, лидеры [(user, n)]).
Future<(List<Achievement>, Map<String, String>, List<(String, int)>)> loadAchievements({String? user}) async {
  final res = await Api.I.pb.send('/api/wc/achievements', query: {if (user != null) 'user': user});
  final defs = [
    for (final d in (res['defs'] as List? ?? const []).whereType<Map>())
      Achievement('${d['code']}', '${d['emoji']}', '${d['title']}', '${d['desc']}'),
  ];
  final mine = {for (final m in (res['mine'] as List? ?? const []).whereType<Map>()) '${m['code']}': '${m['at']}'};
  final top = [for (final t in (res['top'] as List? ?? const []).whereType<Map>()) ('${t['user']}', (t['n'] as num?)?.toInt() ?? 0)];
  return (defs, mine, top);
}

/// Значки достижений (в профиле друга).
class AchievementBadges extends StatefulWidget {
  const AchievementBadges({super.key, required this.userId});
  final String userId;

  @override
  State<AchievementBadges> createState() => _AchievementBadgesState();
}

class _AchievementBadgesState extends State<AchievementBadges> {
  List<Achievement> got = [];

  @override
  void initState() {
    super.initState();
    loadAchievements(user: widget.userId).then((r) {
      if (mounted) setState(() => got = r.$1.where((a) => r.$2.containsKey(a.code)).toList());
    }).catchError((_) {});
  }

  @override
  Widget build(BuildContext context) {
    if (got.isEmpty) return const SizedBox.shrink();
    return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
      const SizedBox(height: 14),
      Text('НАГРАДЫ · ${got.length}', style: W.small.copyWith(fontWeight: FontWeight.w700, letterSpacing: 0.6)),
      const SizedBox(height: 6),
      Wrap(spacing: 6, runSpacing: 6, children: [
        for (final a in got) Tooltip(message: '${a.title} — ${a.desc}', child: Chip(label: Text('${a.emoji} ${a.title}'))),
      ]),
    ]);
  }
}

/// Вкладка «Награды» в разделе «Друзья»: мои достижения, лидеры и ближайшие дни рождения.
class AchievementsTab extends StatefulWidget {
  const AchievementsTab({super.key});

  @override
  State<AchievementsTab> createState() => _AchievementsTabState();
}

class _AchievementsTabState extends State<AchievementsTab> with AutomaticKeepAliveClientMixin {
  List<Achievement> defs = [];
  Map<String, String> mine = {};
  List<(String, int)> top = [];
  List<(String, String, int)> birthdays = []; // user, ММ-ДД, через сколько дней
  bool loading = true;
  String? error;

  @override
  bool get wantKeepAlive => true;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    setState(() {
      loading = true;
      error = null;
    });
    try {
      final r = await loadAchievements();
      defs = r.$1;
      mine = r.$2;
      top = r.$3;
      final b = await Api.I.pb.send('/api/wc/birthdays');
      birthdays = [
        for (final x in (b as List).whereType<Map>())
          if (((x['in'] as num?) ?? -1) >= 0) ('${x['user']}', '${x['birthday']}', (x['in'] as num).toInt()),
      ]..sort((a, b) => a.$3.compareTo(b.$3));
    } on ClientException catch (e) {
      error = e.statusCode == 404 ? 'Обнови Winter Chat Server через Winter Hub — в старом нет наград.' : Api.errorText(e);
    } catch (e) {
      error = Api.errorText(e);
    }
    if (mounted) setState(() => loading = false);
  }

  Future<void> _setMyBirthday() async {
    final cur = Api.I.users[Api.I.myId]?.getStringValue('birthday') ?? '';
    final v = await pickBirthday(context, cur);
    if (v == null || !mounted) return;
    if (await saveBirthday(context, v)) await _load();
  }

  @override
  Widget build(BuildContext context) {
    super.build(context);
    if (loading) return const Center(child: CircularProgressIndicator());
    if (error != null) {
      return Center(
        child: Padding(
          padding: const EdgeInsets.all(20),
          child: Column(mainAxisSize: MainAxisSize.min, children: [
            Text(error!, style: W.body, textAlign: TextAlign.center),
            const SizedBox(height: 10),
            OutlinedButton(onPressed: _load, child: const Text('Повторить')),
          ]),
        ),
      );
    }
    final myBd = Api.I.users[Api.I.myId]?.getStringValue('birthday') ?? '';
    return RefreshIndicator(
      onRefresh: _load,
      child: ListView(padding: const EdgeInsets.all(14), children: [
        Text('Мои награды · ${mine.length} из ${defs.length}', style: W.h2),
        const SizedBox(height: 4),
        Text('Выдаются сами: за игры в чате, раннер, Winter Arc, клипы из Джарвиса и другое.', style: W.small),
        const SizedBox(height: 10),
        GridView.count(
          crossAxisCount: MediaQuery.of(context).size.width > 700 ? 4 : 2,
          shrinkWrap: true,
          physics: const NeverScrollableScrollPhysics(),
          mainAxisSpacing: 8,
          crossAxisSpacing: 8,
          childAspectRatio: 1.9,
          children: [
            for (final a in defs)
              Opacity(
                opacity: mine.containsKey(a.code) ? 1 : 0.38,
                child: Container(
                  padding: const EdgeInsets.all(10),
                  decoration: BoxDecoration(
                    color: W.surface2,
                    borderRadius: BorderRadius.circular(12),
                    border: Border.all(color: mine.containsKey(a.code) ? W.ice : W.border),
                  ),
                  child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                    Text('${a.emoji} ${a.title}', style: W.body.copyWith(fontWeight: FontWeight.w700), maxLines: 1, overflow: TextOverflow.ellipsis),
                    const SizedBox(height: 2),
                    Expanded(child: Text(a.desc, style: W.small, maxLines: 2, overflow: TextOverflow.ellipsis)),
                  ]),
                ),
              ),
          ],
        ),
        if (top.isNotEmpty) ...[
          const SizedBox(height: 18),
          Text('Больше всех наград', style: W.h2),
          const SizedBox(height: 6),
          for (final (i, t) in top.take(10).indexed)
            ListTile(
              dense: true,
              leading: UserAvatar(t.$1, size: 32),
              title: Text('${i + 1}. ${Api.I.nameOf(t.$1)}'),
              trailing: Text('${t.$2} 🏅', style: W.h2),
            ),
        ],
        const SizedBox(height: 18),
        Row(children: [
          Expanded(child: Text('🎂 Дни рождения', style: W.h2)),
          TextButton(onPressed: _setMyBirthday, child: Text(myBd.isEmpty ? 'Указать свой' : 'Мой: ${birthdayText(myBd)}')),
        ]),
        if (birthdays.isEmpty)
          Text('Пока никто не указал. Укажи свой — в этот день сервер поздравит тебя в группе «📢 Winter Hub».', style: W.small)
        else
          for (final b in birthdays.take(20))
            ListTile(
              dense: true,
              leading: UserAvatar(b.$1, size: 32),
              title: Text(Api.I.nameOf(b.$1)),
              subtitle: Text(birthdayText(b.$2)),
              trailing: Text(birthdayIn(b.$3), style: W.body.copyWith(color: b.$3 == 0 ? W.warn : null)),
            ),
      ]),
    );
  }
}
