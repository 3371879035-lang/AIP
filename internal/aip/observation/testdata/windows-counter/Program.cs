using System.Drawing;
using System.Windows.Forms;

ApplicationConfiguration.Initialize();

var count = 0;
var form = new Form
{
    Name = "CounterWindow",
    AccessibleName = "AIP Counter",
    Text = "AIP Counter",
    ClientSize = new Size(320, 160),
    StartPosition = FormStartPosition.CenterScreen
};
var display = new Label
{
    Name = "CounterDisplay",
	AccessibleName = "Count: 0",
    Text = "Count: 0",
    AutoSize = true,
    Location = new Point(32, 32)
};
var increment = new Button
{
    Name = "IncrementButton",
    AccessibleName = "Increment",
    Text = "Increment",
    AutoSize = true,
    Location = new Point(32, 72)
};
increment.Click += (_, _) =>
{
    count++;
    display.Text = $"Count: {count}";
	display.AccessibleName = display.Text;
};
form.Controls.Add(display);
form.Controls.Add(increment);
Application.Run(form);
