import 'package:flutter_test/flutter_test.dart';
import 'package:winter_chat/screens/achievements_tab.dart';
import 'package:winter_chat/screens/draw_screen.dart';

void main() {
  test('день рождения словами', () {
    expect(birthdayText('12-31'), '31 декабря');
    expect(birthdayText('03-08'), '8 марта');
    expect(birthdayText(''), '');
    expect(birthdayText('13-01'), '');
    expect(birthdayIn(0), contains('сегодня'));
    expect(birthdayIn(1), 'завтра');
    expect(birthdayIn(22), 'через 22 дня');
    expect(birthdayIn(5), 'через 5 дней');
  });

  test('штрихи: прореживание и разбор с сервера', () {
    final p = [0, 0, 1, 1, 2, 2, 50, 50, 51, 51, 100, 100];
    final t = thinPoints(p);
    expect(t.first, 0);
    expect(t.sublist(t.length - 2), [100, 100]); // последняя точка всегда остаётся
    expect(t.length, lessThan(p.length));
    final list = DrawStroke.listFrom([
      {'c': 2, 'w': 1, 'p': [1, 2, 3, 4]},
      'мусор',
    ]);
    expect(list.length, 1);
    expect(list.first.c, 2);
    expect(list.first.toJson()['p'], [1, 2, 3, 4]);
  });
}
